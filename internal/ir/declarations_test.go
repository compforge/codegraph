package ir

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/compforge/codegraph/pkg"
)

// +case=A declaration group and its proofs survive later admissions. A solve
// can enrich its local copy without changing the source or a prior solve.
// +link=component://docs/ir/README.md#声明与符号身份
func TestIncrementalDeclarations(t *testing.T) {
	ctx := t.Context()
	g := NewSources(AnalysisScope{})
	d := Declaration{Name: "run", Kind: "function", Parent: -1}
	f := Facts{Path: "z.ts", Declarations: []Declaration{d, d}, DeclarationGroups: [][]int{{1, 0}}}
	g.AddDocument(f)
	first := g.ForkSources()
	if err := first.Index.DeclareSources(ctx); err != nil {
		t.Fatal(err)
	}
	a, b := DeclarationRef(f.Path, 0), DeclarationRef(f.Path, 1)
	group := first.Index.groups[a]
	if group == nil || group.ID.Anchor != b || group != g.Index.groups[b] || len(g.Index.Edges) != 4 || len(g.Index.pendingDeclarations) != 0 {
		t.Fatal("missing retained declarations")
	}
	loc := first.Index.Nodes[a].Location
	g.AddDocument(f)
	g.AddDocument(Facts{Path: "a.ts", Declarations: []Declaration{d}})
	second := g.ForkSources()
	slices.Sort(second.Scope.Names)
	if got := second.Index.pendingDeclarations; !slices.Equal(got, []string{"a.ts"}) {
		t.Fatal(got)
	}
	x := second.Index
	second.BeginAnalysis(Limits{Entities: 6, Relations: 6, Evidence: 7})
	if err := x.DeclareSources(ctx); err != nil {
		t.Fatal(err)
	}
	if x.groups[a] != group || x.Nodes[a].Location != loc || len(first.Index.Edges) != 4 || len(x.Edges) != 6 || x.EvidenceCount != 6 {
		t.Fatal("duplicate or replaced declaration")
	}
	for i, e := range x.Edges {
		if id, ok := g.Index.EdgeID(e); !ok || id != i {
			t.Fatalf("edge %d has source index %d, present=%v", i, id, ok)
		}
	}
	n := x.Nodes[a]
	n.QualifiedName = "scope.run"
	x.Nodes[a] = n
	edge := x.Edges[0]
	edge.Evidence = []Evidence{{Basis: "additional", Confidence: Exact}}
	x.Add(edge)
	if x.EvidenceCount != 7 || len(x.Edges) != 6 || g.Index.Nodes[a].QualifiedName != "" || len(g.Index.Edges[0].Evidence) != 1 || len(first.Index.Edges[0].Evidence) != 1 {
		t.Fatal("solve changed shared evidence or a previous publication")
	}
}

// +case=A failed declaration pass leaves the pending documents available
// for retry. A staged success remains private until admission commits.
// +link=component://docs/ir/README.md#事实的生命周期
func TestDeclarationRollback(t *testing.T) {
	g := NewSources(AnalysisScope{})
	d := Declaration{Name: "X", Kind: "class", Parent: -1}
	g.AddDocument(Facts{Path: "a.ts", Declarations: []Declaration{d, d}, DeclarationGroups: [][]int{{0, 1}}})
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		ctx    context.Context
		limits Limits
		want   error
	}{
		{canceled, Limits{}, context.Canceled},
		{t.Context(), Limits{Entities: 3}, ErrEntityLimit},
		{t.Context(), Limits{Relations: 1}, ErrEdgeLimit},
		{t.Context(), Limits{Evidence: 1}, ErrEvidenceLimit},
	} {
		work := g.ForkSources()
		work.BeginAnalysis(tc.limits)
		if err := work.Index.DeclareSources(tc.ctx); !errors.Is(err, tc.want) {
			t.Fatalf("got %v, want %v", err, tc.want)
		}
		if len(g.Index.Nodes) != 2 || len(g.Index.Edges) != 0 || len(g.Index.groups) != 0 || len(g.Index.pendingDeclarations) != 1 {
			t.Fatal("partial declaration reached the source graph")
		}
	}
	work := g.ForkSources()
	if err := work.Index.DeclareSources(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		limits Limits
		want   error
	}{
		{Limits{Entities: 3}, ErrEntityLimit},
		{Limits{Relations: 1}, ErrEdgeLimit},
		{Limits{Evidence: 1}, ErrEvidenceLimit},
	} {
		work := g.ForkSources()
		work.BeginAnalysis(tc.limits)
		if !errors.Is(work.Index.Err(), tc.want) {
			t.Fatalf("retained budget: %v, want %v", work.Index.Err(), tc.want)
		}
	}
	stage := g.StageSources()
	stage.AddDocument(Facts{Path: "b.ts", Declarations: []Declaration{d}})
	if err := stage.ForkSources().Index.DeclareSources(t.Context()); err != nil {
		t.Fatal(err)
	}
	ref := DeclarationRef("b.ts", 0)
	if stage.Index.Nodes[ref].NodeKind != pkg.Class || g.Index.Nodes[ref].Location != nil || len(g.Index.Edges) != 4 {
		t.Fatal("staging did not isolate the declaration delta")
	}
}

// +case=Nested members survive a later solve with their lexical parents and
// constructor lookup. A failed pass or a solve-local member cannot leak back.
// +link=component://docs/ir/README.md#声明与符号身份
func TestIncrementalMembers(t *testing.T) {
	g := NewSources(AnalysisScope{})
	const path = "box.ts"
	g.AddDocument(Facts{Path: path, Declarations: []Declaration{
		{Name: "Box", Kind: "class", Parent: -1, Span: Span{End: 40}},
		{Name: "constructor", Kind: "constructor", Parent: 0, Span: Span{Start: 4, End: 12}},
		{Name: "run", Kind: "method", Parent: 0, Span: Span{Start: 15, End: 25}},
	}})
	owner, ctor, method := DeclarationRef(path, 0), DeclarationRef(path, 1), DeclarationRef(path, 2)
	for _, tc := range []struct {
		limits Limits
		want   error
	}{
		{Limits{Relations: 7}, ErrEdgeLimit},
		{Limits{Evidence: 7}, ErrEvidenceLimit},
	} {
		work := g.ForkSources()
		work.BeginAnalysis(tc.limits)
		if err := work.Index.DeclareSources(t.Context()); !errors.Is(err, tc.want) {
			t.Fatalf("got %v, want %v", err, tc.want)
		}
		if len(g.Index.Edges) != 0 || len(g.Index.members) != 0 || len(g.Index.constructors) != 0 {
			t.Fatal("partial structure escaped a failed pass")
		}
	}
	if err := g.ForkSources().Index.DeclareSources(t.Context()); err != nil {
		t.Fatal(err)
	}
	check := func(x *Index) {
		t.Helper()
		if len(x.Edges) != 8 || x.EvidenceCount != 8 || !slices.Equal(x.Namespace(owner).Members("run"), []Ref{method}) || !slices.Equal(x.Constructors(owner), []Ref{ctor}) {
			t.Fatalf("inconsistent structure: edges=%v members=%v constructors=%v", x.Edges, x.members, x.constructors)
		}
		for _, kind := range []pkg.RelationKind{pkg.Encloses, pkg.Contains} {
			if _, ok := x.EdgeID(Edge{Edge: owner.To(method), RelationKind: kind, Path: path, Span: Span{Start: 15, End: 25}}); !ok {
				t.Fatalf("missing %s", kind)
			}
		}
	}
	check(g.Index)
	work := g.ForkSources()
	work.BeginAnalysis(Limits{Relations: 8, Evidence: 8})
	if err := work.Index.DeclareSources(t.Context()); err != nil {
		t.Fatal(err)
	}
	check(work.Index)
	stage := g.StageSources()
	extra := SyntheticRef("extra")
	stage.Index.RegisterNodes(Organization{Nodes: []Node{{Node: extra.Node(), Name: "run", NodeKind: pkg.Constructor}}})
	stage.Index.Add(Edge{Edge: owner.To(extra), RelationKind: pkg.Contains})
	if len(stage.Index.Namespace(owner).Members("run")) != 2 || len(stage.Index.Constructors(owner)) != 2 {
		t.Fatal("missing staged member")
	}
	check(g.Index)
	check(work.Index)
}
