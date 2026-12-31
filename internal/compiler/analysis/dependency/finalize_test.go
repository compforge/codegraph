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
		g := ir.NewGraph(ir.NewAnalysisScope(map[string]ir.Facts{"a": f}), ir.Limits{Relations: limit, Evidence: 3})
		g.Uses["a"] = []ir.Use{{UseSite: ir.UseSite{Form: ir.NameUse, Owner: -1}, Bindings: []ir.UseBinding{
			{Target: x, Roles: ir.RoleRead | ir.RoleWrite, Evidence: ir.Evidence{Basis: "assignment", Confidence: ir.Constrained}},
			{Target: y, Roles: ir.RoleType, Evidence: ir.Evidence{Basis: "annotation", Confidence: ir.Speculative}},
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
		if e.RelationKind != o.Kind {
			t.Fatal(e, o)
		}
		switch e.RelationKind {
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
// +link=component://docs/compiler/README.md#依赖发现与细化
func TestFinalizeOccurrencesOnce(t *testing.T) {
	clause, modifier := ir.Span{Start: 10, End: 14}, ir.Span{Start: 20, End: 25}
	f := ir.Facts{Path: "file", TypeRelations: []ir.TypeRelation{{Kind: "extends", Basis: "extends", Owner: 0, Name: "Base", Span: clause}},
		References: []ir.Reference{{Name: "mark", Kind: pkg.Decorates, Owner: 0, Decorated: 1, Span: modifier}}}
	owner, base, decorator := ir.DeclarationRef(f.Path, 0), ir.DeclarationRef(f.Path, 2), ir.DeclarationRef("other", 0)
	g := ir.NewGraph(ir.NewAnalysisScope(map[string]ir.Facts{f.Path: f}), ir.Limits{Relations: 3, Evidence: 4})
	g.Plan.DemandDriven = true
	if err := BindHeritage(t.Context(), g, g.Scope.Names, 4, func(ir.Facts, ir.TypeRelation, int) ([]ir.BindingTarget, error) {
		return []ir.BindingTarget{{Ref: base, Confidence: ir.Exact}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := g.IndexHierarchy(t.Context()); err != nil {
		t.Fatal(err)
	}
	g.Index.AddEvidence(
		ir.EdgeKey{Source: ir.DeclarationRef(f.Path, 1), Target: decorator, Path: f.Path, Kind: pkg.Implements, Span: modifier},
		ir.Evidence{Basis: "method_contract", Confidence: ir.Constrained},
	)
	g.AddUse(f.Path, ir.Use{UseSite: ir.UseSite{Form: pkg.Decorates, Owner: 0, Decorated: 1}, Bindings: []ir.UseBinding{
		{Target: decorator, Roles: ir.RoleDecorator, Evidence: ir.Evidence{Basis: "binding", Confidence: ir.Exact}},
		{Target: decorator, Roles: ir.RoleDecorator, Evidence: ir.Evidence{Basis: "alias", Confidence: ir.Constrained}},
	}})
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
		if e.RelationKind != ir.DecoratorBinding || e.RelationKind == pkg.Decorates || e.Source != owner || e.Target != decorator || e.Span != modifier || len(e.Evidence) != 2 || e.Confidence != ir.Exact {
			t.Fatal(e)
		}
	}
}

// +case=Cancellation and a failed second proof cannot publish partial navigation.
func TestFinalizeFailure(t *testing.T) {
	f := ir.Facts{Path: "file", References: []ir.Reference{{Name: "x", Owner: -1}}}
	g := ir.NewGraph(ir.NewAnalysisScope(map[string]ir.Facts{f.Path: f}), ir.Limits{Evidence: 1})
	g.Uses[f.Path] = []ir.Use{
		{UseSite: ir.UseSite{Form: ir.NameUse, Owner: -1}},
		{UseSite: ir.UseSite{Form: ir.ReadWriteUse, Owner: -1}, Bindings: []ir.UseBinding{{Target: ir.DocumentRef("b"), Roles: ir.RoleRead | ir.RoleWrite, Evidence: ir.Evidence{Confidence: ir.Exact}}}},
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
	g := ir.NewGraph(ir.NewAnalysisScope(map[string]ir.Facts{"a": f}), ir.Limits{})
	g.Plan.DemandDriven = true
	g.AddUse("a", ir.Use{UseSite: ir.UseSite{Form: ir.NameUse, Owner: -1}, Bindings: []ir.UseBinding{
		{Target: ir.DeclarationRef("a", 0), Evidence: ir.Evidence{Confidence: ir.Constrained}},
		{Target: ir.DeclarationRef("b", 0), Evidence: ir.Evidence{Confidence: ir.Constrained}},
	}})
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

// +case=Coincident clauses have independent targets and findings before
// navigation exists. Only the bound clause can navigate its edges.
func TestHeritageIdentity(t *testing.T) {
	span := ir.Span{Start: 4, End: 8}
	f := ir.Facts{Path: "file", TypeRelations: []ir.TypeRelation{
		{Kind: "extends", Name: "Missing", Span: span},
		{Kind: "extends", Name: "Base", Span: span, Basis: "extends"},
		{Kind: "extends", Name: "Other", Span: span},
	}}
	g := ir.NewGraph(ir.NewAnalysisScope(map[string]ir.Facts{f.Path: f}), ir.Limits{Relations: 2, Evidence: 2})
	lookup := func(_ ir.Facts, h ir.TypeRelation, remaining int) ([]ir.BindingTarget, error) {
		if h.Name == "Other" && remaining != 0 {
			t.Fatal("remaining evidence", remaining)
		}
		if h.Name != "Base" {
			return nil, nil
		}
		return []ir.BindingTarget{
			{Ref: ir.DeclarationRef("a", 0), Confidence: ir.Constrained},
			{Ref: ir.DeclarationRef("b", 0), Confidence: ir.Constrained},
		}, nil
	}
	if err := BindHeritage(t.Context(), g, g.Scope.Names, 2, lookup); err != nil {
		t.Fatal(err)
	}
	findings := slices.Collect(g.Findings())
	if len(findings) != 2 || len(g.ResolutionCounts()) != 0 || g.Index.Occurrences != nil {
		t.Fatal(findings, g.ResolutionCounts(), g.Index.Occurrences)
	}
	v, err := g.View(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	uses := slices.Collect(v.Uses(f.Path))
	if len(uses) != 3 || uses[1].Status != pkg.StatusAmbiguous || len(uses[1].Bindings) != 2 {
		t.Fatal(uses)
	}
	for id, got := range v.UseSpans(f.Path) {
		u, finding := v.Use(f.Path, id)
		if got != span || u.Ordinal != id || (finding != nil) != (id != 1) || finding != nil && finding.Reference != f.TypeRelations[id].Name {
			t.Fatal(id, got, u, finding)
		}
	}
	if err := Finalize(t.Context(), g); err != nil {
		t.Fatal(err)
	}
	sites := g.Index.Occurrences[f.Path]
	if len(sites) != 3 || len(sites[0].Edges) != 0 || !slices.Equal(sites[1].Edges, []int{0, 1}) || len(sites[2].Edges) != 0 {
		t.Fatal(sites)
	}
}

func TestFinalizeMissingHeritageEdge(t *testing.T) {
	f := ir.Facts{Path: "file", TypeRelations: []ir.TypeRelation{{Kind: "extends"}}}
	g := ir.NewGraph(ir.NewAnalysisScope(map[string]ir.Facts{f.Path: f}), ir.Limits{})
	g.Index.AddEvidence(
		ir.EdgeKey{Kind: pkg.Declares, Path: f.Path},
		ir.Evidence{Confidence: ir.Exact},
	)
	g.Uses[f.Path] = []ir.Use{{UseSite: ir.UseSite{Form: pkg.Extends}, Bindings: []ir.UseBinding{{Target: ir.DeclarationRef(f.Path, 1)}}}}
	if err := Finalize(t.Context(), g); err == nil || g.Index.Occurrences != nil {
		t.Fatal("missing clause linked to unrelated edge zero")
	}
}

// +case=Navigation storage follows the analysis level. Multiple proofs of
// one role share a site, while unresolved read/write syntax still has two.
// +link=component://docs/resource.md#关系存储
func TestFinalizeNavigationCapacity(t *testing.T) {
	f := ir.Facts{Path: "a", References: []ir.Reference{{Name: "x"}, {Name: "y"}, {Name: "z"}}}
	b := ir.UseBinding{Target: ir.DeclarationRef("a", 0), Roles: ir.RoleRead | ir.RoleWrite, Evidence: ir.Evidence{Basis: "first", Confidence: ir.Exact}}
	other := b
	other.Basis = "second"
	for _, demand := range []bool{false, true} {
		g := ir.NewGraph(ir.NewAnalysisScope(map[string]ir.Facts{"a": f}), ir.Limits{})
		g.Plan.DemandDriven = demand
		g.Uses["a"] = []ir.Use{
			{UseSite: ir.UseSite{Form: ir.ReadWriteUse, Owner: -1}, Bindings: []ir.UseBinding{b, other}},
			{UseSite: ir.UseSite{Form: ir.ReadWriteUse, Ordinal: 1, Owner: -1}},
			{UseSite: ir.UseSite{Form: ir.CallTargetUse, Ordinal: 2, Owner: -1}},
		}
		if err := Finalize(t.Context(), g); err != nil {
			t.Fatal(err)
		}
		sites := g.Index.Occurrences["a"]
		want := 4
		if demand {
			want = 0
		}
		if len(sites) != want || cap(sites) != want || len(g.Index.Edges) != 2 || g.Index.EvidenceCount != 4 {
			t.Fatalf("demand=%v sites=%v capacity=%d edges=%v", demand, sites, cap(sites), g.Index.Edges)
		}
	}
}

// +case=O1 can defer an ordinary local read, but a closure still needs
// the capture relationship to its enclosing declaration.
// +link=component://docs/ir/README.md#使用位置完整性
func TestCaptureWithDeferredRole(t *testing.T) {
	f := ir.Facts{Path: "a", Declarations: []ir.Declaration{
		{Kind: "function", Parent: -1},
		{Kind: "variable", Parent: 0},
		{Kind: "function", Parent: 0},
	}}
	g := ir.NewGraph(ir.NewAnalysisScope(map[string]ir.Facts{"a": f}), ir.Limits{})
	g.Plan.DemandDriven = true
	for _, owner := range []int{0, 2} {
		u := ir.Use{UseSite: ir.UseSite{Form: ir.NameUse, Owner: owner}, Bindings: []ir.UseBinding{{Target: ir.DeclarationRef("a", 1)}}}
		u.Resolve(g.Index, pkg.OriginUnknown, pkg.StatusUnresolved)
		g.AddUse("a", u)
	}
	if err := RefineUses(t.Context(), g); err != nil {
		t.Fatal(err)
	}
	uses := g.Uses["a"]
	if uses[0].Bindings[0].Roles != 0 || uses[1].Bindings[0].Roles != ir.RoleRead|ir.RoleCapture {
		t.Fatal(uses)
	}
}
