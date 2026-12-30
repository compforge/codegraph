package pipeline

import (
	"bytes"
	"encoding/gob"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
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
	restored, err := ir.DecodeCheckpoint(t.Context(), gob.NewDecoder(&data), input.Plan, cfg.Limits)
	if err != nil {
		t.Fatal(err)
	}
	for _, graph := range []*ir.Graph{g, restored} {
		refs := map[string]ir.Ref{}
		for ref, e := range graph.Index.Entities {
			if e.IsType() {
				refs[e.Name] = ref
			}
		}
		for _, name := range []string{"Item", "Record", "Left", "Right", "Open", "Choice"} {
			ref, exists := refs[name]
			if !exists {
				t.Fatalf("missing type %s", name)
			}
			target, ok := graph.Index.ResolveTypeAlias(ref)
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
			got, err := graph.Resolution.Hierarchy.LookupMember(t.Context(), roots, "id", func(ir.Ref) bool { return true }, 1)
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
		if err := Finish(t.Context(), graph, cfg.Limits); err != nil {
			t.Fatal(err)
		}
		direct := map[string]string{}
		for _, e := range graph.Index.Edges {
			if e.Kind == pkg.Aliases && graph.Index.Entities[e.Source].Kind == pkg.TypeAlias {
				direct[graph.Index.Entities[e.Source].Name] = graph.Index.Entities[e.Target].Name
			}
		}
		if len(direct) != 4 || direct["Record"] != "Item" || direct["Item"] != "Entry" || direct["Left"] != "Right" || direct["Right"] != "Left" {
			t.Fatalf("direct type bindings = %v", direct)
		}
	}
}
