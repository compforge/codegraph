package pipeline

import (
	"bytes"
	"encoding/gob"
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/graph"
)

// +case=The terminal type is derived from the same direct edges before
// and after restoring a checkpoint. No checker or source parser is needed.
// +link=component://docs/compiler/analysis.md#直接类型别名
func TestTypeAliasCheckpoint(t *testing.T) {
	input := prepareProgram(t, map[string]string{
		"model.ts": "export interface Entry { id: number }",
		"app.ts": `import type {Entry} from "./model"
 type Item = Entry
 type Record = Item
 type Left = Right
 type Right = Left
 type Open = Missing
 type Choice = Item | Record`,
	})
	cfg := Config{Limits: ir.Limits{Entities: 200, Relations: 500, Evidence: 500, TypeSteps: 10000, FlowSteps: 10000}}
	g, err := cfg.Begin(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	var data bytes.Buffer
	if err := g.EncodeCheckpoint(t.Context(), gob.NewEncoder(&data)); err != nil {
		t.Fatal(err)
	}
	restored, err := ir.DecodeCheckpoint(t.Context(), gob.NewDecoder(&data), input.Graph.Plan, cfg.Limits)
	if err != nil {
		t.Fatal(err)
	}
	for _, snapshot := range []*ir.Graph{g, restored} {
		refs := map[string]ir.Ref{}
		for ref, e := range snapshot.Index.Nodes {
			if e.IsType() {
				refs[e.Name] = ref
			}
		}
		for _, name := range []string{"Item", "Record", "Left", "Right", "Open", "Choice"} {
			ref, exists := refs[name]
			if !exists {
				t.Fatalf("missing type %s", name)
			}
			want := graph.O2
			switch name {
			case "Open":
				want = graph.O0
			case "Choice":
				want = graph.Unknown
			}
			if n := snapshot.Index.Nodes[ref]; n.Level != want {
				t.Errorf("%s level = %q, want %q, binding %+v", name, n.Level, want, n.Alias)
			}
			target, ok := snapshot.Index.ResolveTypeAlias(ref)
			if name == "Item" || name == "Record" {
				if !ok || target != refs["Entry"] {
					t.Errorf("%s resolved to %v, %v", name, target, ok)
				}
			} else if ok {
				t.Errorf("%s resolved to %v", name, target)
			}
		}
		for _, name := range []string{"Record", "Left", "Open", "Choice"} {
			roots := []ir.BindingTarget{{Ref: refs[name], Confidence: ir.Exact}}
			got, err := snapshot.Resolution.Hierarchy.LookupMember(t.Context(), roots, "id", func(ir.Ref) bool { return true }, 1)
			if err != nil {
				t.Fatal(err)
			}
			if name == "Record" {
				if len(got) != 1 || got[0].Path != "model.ts" || got[0].Inherited {
					t.Errorf("expected direct Entry.id through Record, got %v", got)
				}
			} else if len(got) != 0 {
				t.Errorf("%s unexpectedly exposed id: %v", name, got)
			}
		}
		if err := Finish(t.Context(), snapshot, cfg.Limits); err != nil {
			t.Fatal(err)
		}
		direct := map[string]string{}
		for _, e := range snapshot.Index.Edges {
			if e.RelationKind == pkg.Aliases && snapshot.Index.Nodes[e.Source].NodeKind == pkg.TypeAlias {
				if e.Level != graph.O2 {
					t.Errorf("alias edge %v level = %q", e.Key(), e.Level)
				}
				direct[snapshot.Index.Nodes[e.Source].Name] = snapshot.Index.Nodes[e.Target].Name
			}
		}
		if len(direct) != 4 || direct["Record"] != "Item" || direct["Item"] != "Entry" || direct["Left"] != "Right" || direct["Right"] != "Left" {
			t.Fatalf("direct type bindings = %v", direct)
		}
	}
}

// +case=An arriving declaration closes a gap. A second star export
// makes the same hop ambiguous without changing the previous graph.
// +link=component://docs/ir/README.md#直接类型别名完整性
func TestTypeAliasProgress(t *testing.T) {
	sources := map[string]string{
		"app.ts": "import type {Entry} from './api'; type Item = Entry; type Identity<T> = T",
		"api.ts": "export * from './one'; export * from './two'",
	}
	cfg := Config{Limits: ir.Limits{Entities: 200, Relations: 500, Evidence: 500, TypeSteps: 10000, FlowSteps: 10000}}
	ctx := graph.GapContext{Through: graph.O1}
	var unique *ir.Index
	var item ir.Ref
	for i, want := range []graph.GapKind{ir.MissingTarget, "", ir.AmbiguousTarget} {
		input := prepareProgram(t, sources)
		input.Graph.Plan = ir.AnalysisPlan{DemandDriven: true}
		g, err := cfg.Begin(t.Context(), input)
		if err != nil {
			t.Fatal(err)
		}
		for ref, n := range g.Index.Nodes {
			if n.NodeKind == pkg.TypeAlias && n.Name == "Item" {
				item = ref
			}
			if n.Name == "Identity" && n.Alias != nil {
				t.Errorf("type parameter classified as a repository alias: %+v", n.Alias)
			}
		}
		n := g.Index.Nodes[item]
		gaps := slices.Collect(n.Gaps(ctx))
		_, ok := g.Index.DirectTypeAlias(item)
		if want == "" {
			if !ok || n.Level != graph.O1 || len(gaps) != 0 {
				t.Fatalf("unique alias: %+v, gaps %v", n.Alias, gaps)
			}
			unique = g.Index
		} else if ok || n.Level != graph.O0 || len(gaps) != 1 || gaps[0].Kind != want {
			t.Fatalf("step %d: binding %+v, level %q, gaps %v, want %s", i, n.Alias, n.Level, gaps, want)
		}
		switch i {
		case 0:
			sources["one.ts"] = "export interface Entry {id: number}"
		case 1:
			sources["two.ts"] = "export interface Entry {name: string}"
		}
	}
	if _, ok := unique.DirectTypeAlias(item); !ok || unique.Nodes[item].Level != graph.O1 {
		t.Fatal("later ambiguity changed the earlier binding")
	}
}
