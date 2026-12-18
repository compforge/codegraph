package lowering

import (
	"errors"
	"testing"

	"github.com/compforge/codegraph/internal/analysis/dependency"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +case=One site can read and write one target while another has only type evidence.
func TestLoweringByBindingRole(t *testing.T) {
	f := ir.Facts{Path: "a", References: []ir.Reference{{Name: "x", Owner: -1}}}
	x, y := ir.DocumentRef("b"), ir.DocumentRef("c")
	build := func(limit int) (*ir.Index, error) {
		g := ir.NewGraph(ir.NewBuildScope(map[string]ir.Facts{"a": f}, ""), ir.Limits{Relations: limit, Evidence: 3})
		g.Uses["a"] = []ir.Use{{UseSite: ir.UseSite{Form: ir.NameUse, Owner: -1}, Bindings: []ir.UseBinding{
			{Target: x, Roles: ir.RoleRead | ir.RoleWrite, Basis: "assignment", Confidence: ir.Constrained},
			{Target: y, Roles: ir.RoleType, Basis: "annotation", Confidence: ir.Speculative},
		}}}
		return g.Index, Dependencies(t.Context(), g)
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

// +case=A cross-document candidate makes the whole site relevant, including local alternatives.
func TestMixedBoundaryUse(t *testing.T) {
	f := ir.Facts{Path: "a", References: []ir.Reference{{Name: "x", Owner: -1}}}
	g := ir.NewGraph(ir.NewBuildScope(map[string]ir.Facts{"a": f}, ""), ir.Limits{})
	g.Plan.DemandDriven = true
	g.Uses["a"] = []ir.Use{{UseSite: ir.UseSite{Form: ir.NameUse, Owner: -1}, Bindings: []ir.UseBinding{
		{Target: ir.DeclarationRef("a", 0), Confidence: ir.Constrained},
		{Target: ir.DeclarationRef("b", 0), Confidence: ir.Constrained},
	}}}
	if err := dependency.RefineUses(t.Context(), g); err != nil {
		t.Fatal(err)
	}
	if err := Dependencies(t.Context(), g); err != nil {
		t.Fatal(err)
	}
	got := g.Index.Occurrences["a"]
	if len(got) != 1 || got[0].Kind != pkg.Reads || len(got[0].Edges) != 2 || len(g.Index.Edges) != 2 {
		t.Fatal(got, g.Index.Edges)
	}
}
