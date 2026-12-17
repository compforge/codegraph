package semantic

import (
	"errors"
	"testing"

	"github.com/compforge/codegraph/pkg"
)

// +case=One site can read and write one target while another has only type evidence.
func TestProjectionByBindingRole(t *testing.T) {
	f := Facts{Path: "a", References: []Reference{{Name: "x", Owner: -1}}}
	x, y := DocumentRef("b"), DocumentRef("c")
	build := func(limit int) (*Index, error) {
		g := NewGraph(NewBuildScope(map[string]Facts{"a": f}, ""), Limits{Relations: limit, Evidence: 3})
		g.Uses["a"] = []Use{{UseSite: UseSite{Form: NameUse, Owner: -1}, Bindings: []UseBinding{
			{Target: x, Roles: RoleRead | RoleWrite, Basis: "assignment", Confidence: Constrained},
			{Target: y, Roles: RoleType, Basis: "annotation", Confidence: Speculative},
		}}}
		return g.Index, g.Project(t.Context())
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
			if e.Target != x || e.Confidence != Constrained {
				t.Fatal(e)
			}
		case pkg.UsesType:
			if e.Target != y || e.Confidence != Speculative {
				t.Fatal(e)
			}
		default:
			t.Fatal(e)
		}
	}
	if _, err := build(2); !errors.Is(err, ErrEdgeLimit) {
		t.Fatal(err)
	}
}

// +case=A cross-document candidate makes the whole site relevant, including local alternatives.
func TestMixedBoundaryUse(t *testing.T) {
	f := Facts{Path: "a", References: []Reference{{Name: "x", Owner: -1}}}
	g := NewGraph(NewBuildScope(map[string]Facts{"a": f}, ""), Limits{})
	g.Plan.DemandDriven = true
	g.Uses["a"] = []Use{{UseSite: UseSite{Form: NameUse, Owner: -1}, Bindings: []UseBinding{
		{Target: DeclarationRef("a", 0), Confidence: Constrained},
		{Target: DeclarationRef("b", 0), Confidence: Constrained},
	}}}
	if err := g.RefineUses(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := g.Project(t.Context()); err != nil {
		t.Fatal(err)
	}
	got := g.Index.Occurrences["a"]
	if len(got) != 1 || got[0].Kind != pkg.Reads || len(got[0].Edges) != 2 || len(g.Index.Edges) != 2 {
		t.Fatal(got, g.Index.Edges)
	}
}
