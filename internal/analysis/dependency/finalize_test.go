package dependency

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +case=One site can read and write one target while another has only type evidence.
func TestFinalizeByBindingRole(t *testing.T) {
	f := ir.Facts{Path: "a", References: []ir.Reference{{Name: "x", Owner: -1}}}
	x, y := ir.DocumentRef("b"), ir.DocumentRef("c")
	build := func(limit int) (*ir.Index, error) {
		g := ir.NewGraph(ir.NewBuildScope(map[string]ir.Facts{"a": f}, ""), ir.Limits{Relations: limit, Evidence: 3})
		g.Uses["a"] = []ir.Use{{UseSite: ir.UseSite{Form: ir.NameUse, Owner: -1}, Bindings: []ir.UseBinding{
			{Target: x, Roles: ir.RoleRead | ir.RoleWrite, Basis: "assignment", Confidence: ir.Constrained},
			{Target: y, Roles: ir.RoleType, Basis: "annotation", Confidence: ir.Speculative},
		}}}
		return g.Index, Finalize(t.Context(), g)
	}
	index, err := build(3)
	if err != nil || len(index.Edges) != 3 || index.EvidenceCount != 3 || len(index.Occurrences["a"]) != 3 {
		t.Fatal(index, err)
	}
	for _, o := range index.Occurrences["a"] {
		if len(o.Edges) != 1 {
			t.Fatal(o)
		}
		e := index.Edges[o.Edges[0]]
		if e.Kind != o.Kind {
			t.Fatal(e, o)
		}
		switch e.Kind {
		case pkg.Reads, pkg.Writes:
			if e.Target != x || e.Confidence != ir.Constrained {
				t.Fatal(e)
			}
		case pkg.UsesType:
			if e.Target != y || e.Confidence != ir.Speculative {
				t.Fatal(e)
			}
		default:
			t.Fatal(e)
		}
	}
	if _, err := build(2); !errors.Is(err, ir.ErrEdgeLimit) {
		t.Fatal(err)
	}
}

// +case=Explicit local clauses retain navigation at O1. A derived
// method contract has no source clause. A decorator's binding proves
// the value read by its owner, distinct from the modified declaration.
// +link=component://docs/compiler.md#依赖发现与细化
func TestFinalizeOccurrencesOnce(t *testing.T) {
	clause, modifier := ir.Span{Start: 10, End: 14}, ir.Span{Start: 20, End: 25}
	f := ir.Facts{Path: "file", TypeRelations: []ir.TypeRelation{{Kind: "extends", Owner: 0, Name: "Base", Span: clause}},
		References: []ir.Reference{{Name: "mark", Kind: pkg.Decorates, Owner: 0, Decorated: 1, Span: modifier}}}
	owner, base, decorator := ir.DeclarationRef(f.Path, 0), ir.DeclarationRef(f.Path, 2), ir.DeclarationRef("other", 0)
	g := ir.NewGraph(ir.NewBuildScope(map[string]ir.Facts{f.Path: f}, ""), ir.Limits{Relations: 3, Evidence: 4})
	g.Plan.DemandDriven = true
	g.Index.Add(ir.Edge{Source: owner, Target: base, Path: f.Path, Kind: pkg.Extends, Span: clause, Basis: "extends", Confidence: ir.Exact})
	if err := g.IndexHierarchy(t.Context()); err != nil {
		t.Fatal(err)
	}
	g.Index.Add(ir.Edge{Source: ir.DeclarationRef(f.Path, 1), Target: decorator, Path: f.Path, Kind: pkg.Implements, Span: modifier, Basis: "method_contract", Confidence: ir.Constrained})
	g.Uses[f.Path] = []ir.Use{{UseSite: ir.UseSite{Form: pkg.Decorates, Owner: 0, Decorated: 1}, Bindings: []ir.UseBinding{
		{Target: decorator, Roles: ir.RoleDecorator, Basis: "binding", Confidence: ir.Exact},
		{Target: decorator, Roles: ir.RoleDecorator, Basis: "alias", Confidence: ir.Constrained},
	}}}
	for range 2 {
		if err := Finalize(t.Context(), g); err != nil {
			t.Fatal(err)
		}
		sites := g.Index.Occurrences[f.Path]
		if len(sites) != 2 || len(g.Index.Edges) != 3 || g.Index.EvidenceCount != 4 {
			t.Fatalf("sites %v, edges %v", sites, g.Index.Edges)
		}
		if sites[0].Kind != pkg.Extends || !slices.Equal(sites[0].Edges, []int{0}) {
			t.Fatal(sites[0])
		}
		use := sites[1]
		if use.Kind != pkg.Decorates || use.Decorated != 1 || !slices.Equal(use.Edges, []int{2}) {
			t.Fatal(use)
		}
		e := g.Index.Edges[use.Edges[0]]
		if e.Kind != ir.DecoratorBinding || e.Kind == pkg.Decorates || e.Source != owner || e.Target != decorator || e.Span != modifier || len(e.Evidence) != 2 || e.Confidence != ir.Exact {
			t.Fatal(e)
		}
	}
}

// +case=Cancellation and a failed second proof cannot publish partial navigation.
func TestFinalizeFailure(t *testing.T) {
	f := ir.Facts{Path: "file", References: []ir.Reference{{Name: "x", Owner: -1}}}
	g := ir.NewGraph(ir.NewBuildScope(map[string]ir.Facts{f.Path: f}, ""), ir.Limits{Evidence: 1})
	g.Uses[f.Path] = []ir.Use{
		{UseSite: ir.UseSite{Form: ir.NameUse, Owner: -1}},
		{UseSite: ir.UseSite{Form: ir.ReadWriteUse, Owner: -1}, Bindings: []ir.UseBinding{{Target: ir.DocumentRef("b"), Roles: ir.RoleRead | ir.RoleWrite, Confidence: ir.Exact}}},
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Finalize(ctx, g); !errors.Is(err, context.Canceled) || g.Index.Occurrences != nil || len(g.Index.Edges) != 0 {
		t.Fatal(err, g.Index.Occurrences, g.Index.Edges)
	}
	for range 2 {
		if err := Finalize(t.Context(), g); !errors.Is(err, ir.ErrEvidenceLimit) || g.Index.Occurrences != nil {
			t.Fatal(err, g.Index.Occurrences)
		}
	}
}

// +case=A cross-document candidate makes the whole site relevant, including local alternatives.
func TestMixedBoundaryUse(t *testing.T) {
	f := ir.Facts{Path: "a", References: []ir.Reference{{Name: "x", Owner: -1}}}
	g := ir.NewGraph(ir.NewBuildScope(map[string]ir.Facts{"a": f}, ""), ir.Limits{})
	g.Plan.DemandDriven = true
	g.Uses["a"] = []ir.Use{{UseSite: ir.UseSite{Form: ir.NameUse, Owner: -1}, Bindings: []ir.UseBinding{
		{Target: ir.DeclarationRef("a", 0), Confidence: ir.Constrained},
		{Target: ir.DeclarationRef("b", 0), Confidence: ir.Constrained},
	}}}
	if err := RefineUses(t.Context(), g); err != nil {
		t.Fatal(err)
	}
	if err := Finalize(t.Context(), g); err != nil {
		t.Fatal(err)
	}
	got := g.Index.Occurrences["a"]
	if len(got) != 1 || got[0].Kind != pkg.Reads || len(got[0].Edges) != 2 || len(g.Index.Edges) != 2 {
		t.Fatal(got, g.Index.Edges)
	}
}
