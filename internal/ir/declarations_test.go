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
		if id, ok := g.Index.EdgeID(e.Key()); !ok || id != i {
			t.Fatalf("edge %d has source index %d, present=%v", i, id, ok)
		}
	}
	n := x.Nodes[a]
	n.QualifiedName = "scope.run"
	x.Nodes[a] = n
	x.AddEvidence(x.Edges[0].Key(), Evidence{Basis: "additional", Confidence: Exact})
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
			if _, ok := x.EdgeID(EdgeKey{Source: owner, Target: method, Kind: kind, Path: path, Span: Span{Start: 15, End: 25}}); !ok {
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
	stage.Index.RegisterNode(Node{Node: extra.Node(), Name: "run", NodeKind: pkg.Constructor})
	stage.Index.AddEvidence(EdgeKey{Source: owner, Target: extra, Kind: pkg.Contains}, Evidence{})
	if len(stage.Index.Namespace(owner).Members("run")) != 2 || len(stage.Index.Constructors(owner)) != 2 {
		t.Fatal("missing staged member")
	}
	check(g.Index)
	check(work.Index)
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
	x := g.Index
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
		if err := w.Index.DeclareSources(ctx); !errors.Is(err, tc.want) {
			t.Fatalf("got %v, want %v", err, tc.want)
		}
		if len(x.Nodes) != 2 || len(x.Edges) != 0 || len(x.ModuleItems) != 0 || len(x.pendingDeclarations) != 1 {
			t.Fatal("partial module declaration reached source")
		}
	}
	first := g.ForkSources()
	if err := first.Index.DeclareSources(ctx); err != nil {
		t.Fatal(err)
	}
	items := x.ModuleItems[path]
	if len(items) != 4 || len(x.Nodes) != 6 || len(x.Edges) != 6 || x.EvidenceCount != 6 {
		t.Fatalf("items=%d nodes=%d edges=%d evidence=%d", len(items), len(x.Nodes), len(x.Edges), x.EvidenceCount)
	}
	doc := DocumentRef(path)
	for _, item := range items {
		node := x.Nodes[item.Ref]
		if node.Location == nil || node.Binding == nil || node.Binding.Site != item.Site {
			t.Fatal("missing source site", item)
		}
		if _, ok := x.EdgeID(EdgeKey{Source: item.Ref, Target: doc, Path: path, Kind: pkg.OccursIn}); !ok {
			t.Fatal("missing owner", item)
		}
		if item.Kind == pkg.Export {
			if _, ok := x.EdgeID(EdgeKey{Source: doc, Target: item.Ref, Path: path, Kind: pkg.Exports}); !ok {
				t.Fatal("missing export", item)
			}
		}
	}
	stage := g.StageSources()
	stage.AddDocument(Facts{Path: "other.ts", Imports: []Import{{Path: "./extra", Form: FormSideEffect}}})
	if err := stage.ForkSources().Index.DeclareSources(ctx); err != nil {
		t.Fatal(err)
	}
	if len(stage.Index.ModuleItems) != 2 || len(x.ModuleItems) != 1 {
		t.Fatal("staged import leaked")
	}
	second := g.ForkSources()
	second.BeginAnalysis(Limits{Entities: 6, Relations: 6, Evidence: 6})
	if err := second.Index.DeclareSources(ctx); err != nil {
		t.Fatal(err)
	}
	for _, work := range []*Index{first.Index, second.Index} {
		if &work.ModuleItems[path][0] != &items[0] || work.Nodes[items[0].Ref].Location != x.Nodes[items[0].Ref].Location || len(work.Edges) != 6 || work.EvidenceCount != 6 {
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
	solve := func() *Index {
		t.Helper()
		x := sources.ForkSources().Index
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
	if old.Nodes[write].BoundImport() == nil || next.Nodes[write].BoundImport() != nil || sources.Index.Nodes[write].BoundImport() != nil {
		t.Fatal("import targets leaked across solves")
	}
	row := old.Nodes[read].Binding.module
	if row != old.Nodes[write].Binding.module || row == next.Nodes[read].Binding.module || row.Failures[1].Name != "write" || len(next.Nodes[write].Binding.module.Failures) != 0 {
		t.Fatal("shared an import decision outside its statement or solve")
	}
	if old.Nodes[save].Binding.ModuleStatus() != ModuleMissing || next.Nodes[save].Binding.ModuleStatus() != ModuleResolved || sources.Index.Nodes[save].Binding.ModuleStatus() != ModuleUnknown {
		t.Fatal("re-export lost its own resolution")
	}
}
