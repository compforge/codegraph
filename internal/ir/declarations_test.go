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
	if err := first.DeclareSources(ctx); err != nil {
		t.Fatal(err)
	}
	a, b := DeclarationRef(f.Path, 0), DeclarationRef(f.Path, 1)
	group := first.groups[a]
	if group == nil || group.ID.Anchor != b || group != g.groups[b] || len(g.Edges) != 4 || len(g.pendingDeclarations) != 0 {
		t.Fatal("missing retained declarations")
	}
	loc := first.Nodes[a].Location
	g.AddDocument(f)
	g.AddDocument(Facts{Path: "a.ts", Declarations: []Declaration{d}})
	second := g.ForkSources()
	slices.Sort(second.Scope.Names)
	if got := second.pendingDeclarations; !slices.Equal(got, []string{"a.ts"}) {
		t.Fatal(got)
	}
	second.BeginAnalysis(Limits{Entities: 6, Relations: 6, Evidence: 7})
	if err := second.DeclareSources(ctx); err != nil {
		t.Fatal(err)
	}
	if second.groups[a] != group || second.Nodes[a].Location != loc || len(first.Edges) != 4 || len(second.Edges) != 6 || second.EvidenceCount != 6 {
		t.Fatal("duplicate or replaced declaration")
	}
	for i, e := range second.Edges {
		if id, ok := g.EdgeID(e.Key()); !ok || id != i {
			t.Fatalf("edge %d has source index %d, present=%v", i, id, ok)
		}
	}
	n := second.Nodes[a]
	n.QualifiedName = "scope.run"
	second.Nodes[a] = n
	second.AddEvidence(second.Edges[0].Key(), Evidence{Basis: "additional", Confidence: Exact})
	if second.EvidenceCount != 7 || len(second.Edges) != 6 || g.Nodes[a].QualifiedName != "" || len(g.Edges[0].Evidence) != 1 || len(first.Edges[0].Evidence) != 1 {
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
		if err := work.DeclareSources(tc.ctx); !errors.Is(err, tc.want) {
			t.Fatalf("got %v, want %v", err, tc.want)
		}
		if len(g.Nodes) != 2 || len(g.Edges) != 0 || len(g.groups) != 0 || len(g.pendingDeclarations) != 1 {
			t.Fatal("partial declaration reached the source graph")
		}
	}
	work := g.ForkSources()
	if err := work.DeclareSources(t.Context()); err != nil {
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
		if !errors.Is(work.Err(), tc.want) {
			t.Fatalf("retained budget: %v, want %v", work.Err(), tc.want)
		}
	}
	stage := g.StageSources()
	stage.AddDocument(Facts{Path: "b.ts", Declarations: []Declaration{d}})
	if err := stage.ForkSources().DeclareSources(t.Context()); err != nil {
		t.Fatal(err)
	}
	ref := DeclarationRef("b.ts", 0)
	if stage.Nodes[ref].NodeKind != pkg.Class || g.Nodes[ref].Location != nil || len(g.Edges) != 4 {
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
		if err := work.DeclareSources(t.Context()); !errors.Is(err, tc.want) {
			t.Fatalf("got %v, want %v", err, tc.want)
		}
		if len(g.Edges) != 0 || len(g.members) != 0 || len(g.constructors) != 0 {
			t.Fatal("partial structure escaped a failed pass")
		}
	}
	if err := g.ForkSources().DeclareSources(t.Context()); err != nil {
		t.Fatal(err)
	}
	check := func(x *Graph) {
		t.Helper()
		if len(x.Edges) != 8 || x.EvidenceCount != 8 || !slices.Equal(x.Namespace(owner).Members("run"), []Ref{method}) || !slices.Equal(x.Constructors(owner), []Ref{ctor}) {
			t.Fatalf("inconsistent structure: edges=%v members=%v constructors=%v", x.Edges, x.members, x.constructors)
		}
		for _, kind := range []pkg.RelationKind{pkg.Encloses, pkg.Contains} {
			if _, ok := x.EdgeID(EdgeKey{Source: owner, Target: method, Kind: kind, Path: path, Span: Span{Start: 15, End: 25}}); !ok {
				t.Fatalf("missing %s", kind)
			}
		}
	}
	check(g)
	work := g.ForkSources()
	work.BeginAnalysis(Limits{Relations: 8, Evidence: 8})
	if err := work.DeclareSources(t.Context()); err != nil {
		t.Fatal(err)
	}
	check(work)
	stage := g.StageSources()
	extra := SyntheticRef("extra")
	stage.RegisterNode(Node{Node: extra.Node(), Name: "run", NodeKind: pkg.Constructor})
	stage.AddEvidence(EdgeKey{Source: owner, Target: extra, Kind: pkg.Contains}, Evidence{})
	if len(stage.Namespace(owner).Members("run")) != 2 || len(stage.Constructors(owner)) != 2 {
		t.Fatal("missing staged member")
	}
	check(g)
	check(work)
}

// +case=Imports and exports contribute stable sites without a namespace.
// A failed export edge must leave the whole document available for retry.
// +link=component://docs/ir/README.md#导入完整性
func TestIncrementalModuleItems(t *testing.T) {
	ctx := t.Context()
	const path = "api.ts"
	g := NewSources(AnalysisScope{})
	g.AddDocument(Facts{Path: path, Imports: []Import{
		{Path: "./lib", Bindings: []ImportBinding{{Name: "read", Local: "load", Form: FormNamed}, {Name: "save", Local: "store", Form: FormNamed}}},
		{Path: "./peer", Bindings: []ImportBinding{{Name: "open", Local: "start", ReExport: true, Form: FormNamed}}},
	}, ExportItems: []ExportItem{{Name: "run", Local: "load", Form: FormNamed}}})
	for _, tc := range []struct {
		limits Limits
		want   error
	}{
		{Limits{Entities: 5}, ErrEntityLimit},
		{Limits{Relations: 5}, ErrEdgeLimit},
		{Limits{Evidence: 5}, ErrEvidenceLimit},
	} {
		w := g.ForkSources()
		w.BeginAnalysis(tc.limits)
		if err := w.DeclareSources(ctx); !errors.Is(err, tc.want) {
			t.Fatalf("got %v, want %v", err, tc.want)
		}
		if len(g.Nodes) != 2 || len(g.Edges) != 0 || len(g.ModuleItems) != 0 || len(g.pendingDeclarations) != 1 {
			t.Fatal("partial module declaration reached source")
		}
	}
	first := g.ForkSources()
	if err := first.DeclareSources(ctx); err != nil {
		t.Fatal(err)
	}
	items := g.ModuleItems[path]
	if len(items) != 4 || len(g.Nodes) != 6 || len(g.Edges) != 6 || g.EvidenceCount != 6 {
		t.Fatalf("items=%d nodes=%d edges=%d evidence=%d", len(items), len(g.Nodes), len(g.Edges), g.EvidenceCount)
	}
	doc := DocumentRef(path)
	for _, item := range items {
		node := g.Nodes[item.Ref]
		if node.Location == nil || node.Binding == nil || node.Binding.Site != item.Site {
			t.Fatal("missing source site", item)
		}
		if _, ok := g.EdgeID(EdgeKey{Source: item.Ref, Target: doc, Path: path, Kind: pkg.OccursIn}); !ok {
			t.Fatal("missing owner", item)
		}
		if item.Kind == pkg.Export {
			if _, ok := g.EdgeID(EdgeKey{Source: doc, Target: item.Ref, Path: path, Kind: pkg.Exports}); !ok {
				t.Fatal("missing export", item)
			}
		}
	}
	stage := g.StageSources()
	stage.AddDocument(Facts{Path: "other.ts", Imports: []Import{{Path: "./extra", Form: FormSideEffect}}})
	if err := stage.ForkSources().DeclareSources(ctx); err != nil {
		t.Fatal(err)
	}
	if len(stage.ModuleItems) != 2 || len(g.ModuleItems) != 1 {
		t.Fatal("staged import leaked")
	}
	second := g.ForkSources()
	second.BeginAnalysis(Limits{Entities: 6, Relations: 6, Evidence: 6})
	if err := second.DeclareSources(ctx); err != nil {
		t.Fatal(err)
	}
	for _, work := range []*Graph{first, second} {
		if &work.ModuleItems[path][0] != &items[0] || work.Nodes[items[0].Ref].Location != g.Nodes[items[0].Ref].Location || len(work.Edges) != 6 || work.EvidenceCount != 6 {
			t.Fatal("rebuilt or double-charged an existing site")
		}
	}
}

// +case=Imports in one statement share a decision. Re-exports follow their
// own statement. No failure or resolution is shared with another solve.
// +link=component://docs/ir/README.md#导入完整性
func TestImportDecisionsAcrossSolves(t *testing.T) {
	ctx := t.Context()
	f := Facts{Path: "api.ts", Imports: []Import{
		{Path: "./lib", Bindings: []ImportBinding{{Name: "read"}, {Name: "write"}}},
		{Path: "./peer", Bindings: []ImportBinding{{Name: "save", ReExport: true}}},
	}}
	sources := NewSources(NewAnalysisScope(map[string]Facts{f.Path: f}))
	solve := func() *Graph {
		t.Helper()
		x := sources.ForkSources()
		if err := x.DeclareSources(ctx); err != nil {
			t.Fatal(err)
		}
		if err := x.PrepareImports(ctx); err != nil {
			t.Fatal(err)
		}
		return x
	}
	old := solve()
	items := old.ModuleItems[f.Path]
	read, write, save := items[0].Ref, items[1].Ref, items[2].Ref
	old.ResolveModule(f, 0, ModuleMatch{Documents: []string{"lib.ts"}})
	old.RecordImportBinding(items[1].Ref, BoundImport{}, "missing_export")
	old.ResolveModule(f, 1, ModuleMatch{})
	next := solve()
	next.ResolveModule(f, 0, ModuleMatch{Documents: []string{"lib.ts"}})
	next.ResolveModule(f, 1, ModuleMatch{Documents: []string{"peer.ts"}})
	if old.Nodes[write].BoundImport() == nil || next.Nodes[write].BoundImport() != nil || sources.Nodes[write].BoundImport() != nil {
		t.Fatal("import targets leaked across solves")
	}
	row := old.Nodes[read].Binding.module
	if row != old.Nodes[write].Binding.module || row == next.Nodes[read].Binding.module || row.Failures[1].Name != "write" || len(next.Nodes[write].Binding.module.Failures) != 0 {
		t.Fatal("shared an import decision outside its statement or solve")
	}
	if old.Nodes[save].Binding.ModuleStatus() != ModuleMissing || next.Nodes[save].Binding.ModuleStatus() != ModuleResolved || sources.Nodes[save].Binding.ModuleStatus() != ModuleUnknown {
		t.Fatal("re-export lost its own resolution")
	}
}
