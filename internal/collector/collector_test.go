package collector

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +case=Reaching definitions, even empty ones, determine collection per document.
func TestCollectDocument(t *testing.T) {
	const path = "a.py"
	facts := ir.Facts{StructuredFlow: ir.StructuredFlow{{}}}
	g := ir.NewGraph(ir.NewAnalysisScope(map[string]ir.Facts{path: facts}), ir.Limits{})
	CollectDocument(g, path)
	if g.Files[path].StructuredFlow == nil {
		t.Fatal("unsolved document lost its flow")
	}
	g.RecordReaching(path, ir.ReachingDefinitions{}, 0)
	CollectDocument(g, path)
	if g.Files[path].StructuredFlow != nil {
		t.Fatal("solved document retained its flow")
	}
}

// +case=An unresolved call has no edge. A type use and an extends clause
// share a public kind but need different syntax tables at the same ordinal.
// +link=component://docs/collector.md
func TestNavigationRoots(t *testing.T) {
	const path = "app.ts"
	source := ir.Facts{
		Path:               path,
		Calls:              []ir.Call{{Name: "local"}, {Name: "missing"}, {Name: "later"}},
		References:         []ir.Reference{{Name: "T"}, {Name: "value"}},
		TypeRelations:      []ir.TypeRelation{{Name: "Base"}},
		ResourceReferences: []ir.ResourceReference{{Name: "asset", Path: "logo.svg"}},
	}
	result := ir.Result{
		Files: map[string]ir.Facts{path: source},
		Uses:  map[string][]ir.Use{path: {{}}},
		Occurrences: map[string][]ir.Occurrence{path: {
			{UseSite: ir.UseSite{Form: pkg.Reads, Ordinal: 1}, Kind: pkg.Reads},
			{UseSite: ir.UseSite{Form: pkg.Calls, Ordinal: 1}, Kind: pkg.Calls},
			{UseSite: ir.UseSite{Form: pkg.UsesType}, Kind: pkg.UsesType, Edges: []int{0}},
			{UseSite: ir.UseSite{Form: pkg.Extends}, Kind: pkg.Extends},
			{UseSite: ir.UseSite{Form: pkg.UsesResource}, Kind: pkg.UsesResource},
		}},
		Edges: []ir.Edge{{}},
	}
	if err := Collect(t.Context(), &result, func(k pkg.NodeKind) bool { return k != pkg.ReadSite }); err != nil {
		t.Fatal(err)
	}
	file := result.Files[path]
	if result.Uses != nil || len(file.Calls) != 2 || len(file.References) != 1 {
		t.Fatal("retained solver inputs or unused syntax tails")
	}
	if source.Calls[2].Name != "later" || source.References[1].Name != "value" {
		t.Fatal("collection changed the next batch's source facts")
	}
	index, err := result.EmitIndex(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	sites := slices.Collect(index.Occurrences(path))
	if len(sites) != 4 || sites[0].Name != "missing" || sites[0].Ordinal != 1 ||
		sites[1].Name != "T" || !slices.Equal(sites[1].Edges, []int{0}) ||
		sites[2].Name != "Base" || sites[3].Resource.Path != "logo.svg" {
		t.Fatalf("changed navigation sites: %+v", sites)
	}
}

// +case=Dependency-only publication retains canonical edges without retaining navigation syntax.
func TestNoNavigation(t *testing.T) {
	const path = "main.go"
	result := ir.Result{
		Files: map[string]ir.Facts{path: {
			Path: path, Calls: []ir.Call{{Name: "save"}}, References: []ir.Reference{{}},
			TypeRelations: []ir.TypeRelation{{}}, ResourceReferences: []ir.ResourceReference{{}},
		}},
		Occurrences: map[string][]ir.Occurrence{path: {
			{UseSite: ir.UseSite{Form: pkg.Calls}, Kind: pkg.Calls, Edges: []int{0}},
		}},
		Edges: []ir.Edge{{}},
	}
	if err := Collect(t.Context(), &result, func(pkg.NodeKind) bool { return false }); err != nil {
		t.Fatal(err)
	}
	file := result.Files[path]
	if file.Calls != nil || file.References != nil || file.TypeRelations != nil || file.ResourceReferences != nil ||
		len(result.Occurrences) != 0 || len(result.Edges) != 1 || file.Path != path {
		t.Fatal("unexpected dependency-only solution")
	}
}

func TestCancelDuringCollection(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := ir.Result{
		Files:       map[string]ir.Facts{"a": {}},
		Occurrences: map[string][]ir.Occurrence{"a": {{Kind: pkg.Reads}, {Kind: pkg.Reads}}},
	}
	calls := 0
	err := Collect(ctx, &result, func(pkg.NodeKind) bool {
		calls++
		cancel()
		return false
	})
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}
