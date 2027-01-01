package ir

import (
	"slices"
	"testing"

	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/graph"
)

func TestGoModuleContextSharedByOrganizationAndImports(t *testing.T) {
	original := ResolutionContext{GoModuleHints: map[string]string{"nested": "example.org/child"}}
	normalized := original.WithGoModule("example.org/root")
	if original.GoModuleHints["."] != "" {
		t.Fatal("mutated supplied context")
	}
	for _, tc := range []struct{ dir, imported, root, module string }{
		{"lib", "example.org/root/lib", ".", "example.org/root"},
		{"nested/lib", "example.org/child/lib", "nested", "example.org/child"},
	} {
		root, module, ok := normalized.GoModule(tc.dir)
		if !ok || root != tc.root || module != tc.module {
			t.Fatal(root, module, ok)
		}
		dir, ok := normalized.GoImportDir(tc.imported)
		if !ok || dir != tc.dir {
			t.Fatal(dir, ok)
		}
		if got, owner := normalized.GoPackage(tc.dir, "p"); got != tc.imported || owner != GoModuleKey(tc.root, tc.module) {
			t.Fatal(got, owner)
		}
	}
	if _, ok := normalized.GoImportDir("example.org/root/nested/lib"); ok {
		t.Fatal("parent import crossed child module boundary")
	}
	override := ResolutionContext{GoModuleHints: map[string]string{".": "example.org/explicit", "a": "example.org/short"}}.WithGoModule("example.org/ignored")
	if _, ok := override.GoImportDir("example.org/ignored/lib"); ok {
		t.Fatal("explicit root ignored")
	}
	for i := 0; i < 50; i++ {
		root, module, ok := override.GoModule("a/lib")
		if !ok || root != "a" || module != "example.org/short" {
			t.Fatal(root, module, ok)
		}
	}
}

// +case=Module lookup uses semantic status independently of diagnostic
// wording. Consumers can stop after the first relevant site.
// +link=component://docs/scheduler.md#根据导入事实调度
func TestMissingModules(t *testing.T) {
	r := Result{imports: map[string][]ModuleResolution{"main": {
		{Status: ModuleDynamic},
		{Status: ModuleUnknown},
		{Status: ModuleMissing, Span: Span{Start: 8}},
		{Status: ModuleMissing, Span: Span{Start: 8}},
	}}}
	want := []ImportID{{Path: "main", Ordinal: 2}, {Path: "main", Ordinal: 3}}
	if got := slices.Collect(r.MissingModules()); !slices.Equal(got, want) {
		t.Fatalf("missing modules at the same offset = %v, want %v", got, want)
	}
	for id := range r.MissingModules() {
		if id != want[0] {
			t.Fatalf("first missing module = %+v", id)
		}
		return
	}
	t.Fatal("missing module was not reported")
}

func moduleIndex(t testing.TB, files map[string]Facts) *Graph {
	t.Helper()
	x := NewSources(NewAnalysisScope(files))
	if err := x.DeclareSources(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := x.PrepareImports(t.Context()); err != nil {
		t.Fatal(err)
	}
	return x
}

// +case=A statement is scored once. Its missing names remain separate
// findings, and resolving the module clears the previous score.
// +link=component://docs/scheduler.md#根据导入事实调度
func TestModuleProgress(t *testing.T) {
	f := Facts{Path: "app.ts", Imports: []Import{{Path: "./lib", Bindings: []ImportBinding{{Name: "foo"}, {Name: "bar"}}}}}
	x := moduleIndex(t, map[string]Facts{f.Path: f})
	r := &x.Result
	x.ResolveModule(f, 0, ModuleMatch{})
	for _, item := range x.ModuleItems[f.Path] {
		x.RecordImportBinding(item.Ref, BoundImport{}, "module_not_loaded")
	}
	check := func(wantVotes, wantNames int) {
		t.Helper()
		var votes, modules, names int
		for range r.MissingModules() {
			votes++
		}
		for finding := range r.Findings() {
			if finding.Module == ModuleMissing {
				modules++
			}
			if finding.Code == "unresolved_import_binding" {
				names++
			}
		}
		if votes != wantVotes || modules != wantVotes || names != wantNames || len(r.recordedFindings) != 0 {
			t.Fatalf("votes=%d module findings=%d names=%d recorded=%v", votes, modules, names, r.recordedFindings)
		}
	}
	check(1, 2)
	x.ResolveModule(f, 0, ModuleMatch{Documents: []string{"lib.ts"}})
	x.RecordImportBinding(x.ModuleItems[f.Path][1].Ref, BoundImport{}, "export_not_bound")
	check(0, 1)
	x.ResolveModule(f, 0, ModuleMatch{Documents: []string{"lib.ts"}})
	check(0, 0)
}

// +case=An import contributes to callee priority only when both the direct
// call and the static module are missing. Resolving either clears the signal.
// +link=component://docs/scheduler.md#按声明查找直接调用
func TestMissingCalleeImports(t *testing.T) {
	f := Facts{Path: "main.ts", Calls: []Call{{Name: "save"}}, Imports: []Import{{
		Path: "./store", Span: Span{Start: 10, End: 42},
		Bindings: []ImportBinding{{Name: "save", ItemSpan: Span{Start: 18, End: 22}}},
	}}}
	x := moduleIndex(t, map[string]Facts{f.Path: f})
	caller := DeclarationRef(f.Path, 1)
	direct := ImportItemRef(f.Path, 0, 0)
	u := Use{UseSite: UseSite{Form: pkg.Calls, Owner: caller.Declaration}, Direct: &direct}
	u.Status = pkg.StatusUnresolved
	r := &x.Result
	r.Uses = map[string][]Use{}
	check := func(use Use, want int) {
		t.Helper()
		r.Uses[f.Path] = []Use{use}
		count := 0
		for id := range x.CalleeQuery(caller).MissingImports(r) {
			if id != (ImportID{Path: f.Path, Ordinal: 0}) {
				t.Fatalf("wrong import: %+v", id)
			}
			count++
		}
		if count != want {
			t.Fatalf("got %d sites, want %d for %+v", count, want, use)
		}
	}
	check(u, 0)
	x.ResolveModule(f, 0, ModuleMatch{})
	check(u, 1)
	if sites := slices.Collect(x.CallerQuery("save").MissingImports(r)); !slices.Equal(sites, []ImportID{{Path: f.Path, Ordinal: 0}}) {
		t.Fatalf("matching caller sites %v", sites)
	}
	if sites := slices.Collect(x.CallerQuery("load").MissingImports(r)); len(sites) != 0 {
		t.Fatalf("unrelated caller sites %v", sites)
	}
	for _, alter := range []func(*Use){
		func(v *Use) { v.Owner = 0 },
		func(v *Use) { v.Form = pkg.Reads },
		func(v *Use) { v.Direct = nil },
		func(v *Use) { v.Status = pkg.StatusDynamic },
		func(v *Use) { v.Status = pkg.StatusUnsupported },
		func(v *Use) { v.Origin = pkg.OriginExternal },
		func(v *Use) { v.Bindings = []UseBinding{{Target: caller, Roles: RoleCall}} },
	} {
		other := u
		alter(&other)
		check(other, 0)
	}
	x.ResolveModule(f, 0, ModuleMatch{Documents: []string{"store.ts"}})
	x.RecordImportBinding(x.ModuleItems[f.Path][0].Ref, BoundImport{}, "missing_export")
	check(u, 0)
}

// +case=A unique chain can cross multiple modules. Conflicting aliases,
// type-only re-exports and cycles never choose a candidate by edge order.
// +link=component://docs/scheduler.md#按声明查找直接调用
func TestReexportCalleePath(t *testing.T) {
	root := Facts{Path: "app.ts", Imports: []Import{{Bindings: []ImportBinding{{Name: "save"}}}}}
	forward := func(path string, offset int) Facts {
		return Facts{Path: path, Imports: []Import{{Span: Span{Start: offset}, Bindings: []ImportBinding{{Name: "persist", Local: "save", ReExport: true, Form: FormNamed}}}}}
	}
	a, b, c := forward("api.ts", 10), forward("service.ts", 20), forward("other.ts", 30)
	x := moduleIndex(t, map[string]Facts{root.Path: root, a.Path: a, b.Path: b, c.Path: c})
	for _, f := range x.Files {
		x.ResolveModule(f, 0, ModuleMatch{})
	}
	x.ResolveModule(root, 0, ModuleMatch{Documents: []string{"api.ts"}})
	x.ResolveModule(a, 0, ModuleMatch{Documents: []string{"service.ts"}})
	start, mid := ImportItemRef(root.Path, 0, 0), ImportItemRef(a.Path, 0, 0)
	end, other := ImportItemRef(b.Path, 0, 0), ImportItemRef(c.Path, 0, 0)
	alias := func(from, to Ref) Edge {
		return Edge{Edge: from.To(to), RelationKind: pkg.Aliases, Confidence: Exact, Evidence: []Evidence{{Confidence: Exact, Basis: "imported_export"}}}
	}
	caller := DeclarationRef(root.Path, 0)
	use := Use{UseSite: UseSite{Form: pkg.Calls, Owner: 0}, Direct: &start}
	use.Status = pkg.StatusUnresolved
	r := &x.Result
	r.Uses = map[string][]Use{root.Path: {use}}
	check := func(want int, edges ...Edge) {
		t.Helper()
		x.Edges = append([]Edge{alias(start, mid)}, edges...)
		// +case=Borrow the prepared rows across resolution. The graph
		// drops its index and both query paths agree on the completed uses.
		// +link=component://docs/resource.md#图视图与邻接索引
		for _, indexed := range []bool{false, true} {
			if indexed {
				if err := x.Topology().Analyze(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			query := x.CalleeQuery(caller)
			if (query.out.rows != nil) != indexed || indexed && query.out.rows != x.topology.out {
				t.Fatal("query did not borrow the existing outgoing rows")
			}
			x.FinishResolution()
			if x.topology != nil {
				t.Fatal("resolution retained the shared index")
			}
			got := slices.Collect(query.MissingImports(r))
			if len(got) != want || want == 1 && got[0] != (ImportID{Path: b.Path, Ordinal: 0}) {
				t.Fatalf("indexed=%v got %v, want %d sites", indexed, got, want)
			}
		}
	}
	check(1, alias(mid, end))
	check(0, alias(mid, end), alias(mid, other))
	check(0, alias(mid, other), alias(mid, end))
	check(0, alias(mid, start))
	weak := alias(mid, end)
	weak.Confidence = Speculative
	check(0, weak)
	check(0, weak, alias(mid, other), alias(mid, end))
	shallow := alias(mid, end)
	shallow.Level = graph.O0
	check(0, shallow)
	check(1, alias(mid, end), weak)
	check(1, weak, alias(mid, end))
	x.Nodes[end].Binding.TypeOnly = true
	check(0, alias(mid, end))
}

// +case=Only a missing module can vote for discovery. A visible candidate
// outside the current goal stays incomplete without promoting the import.
// +link=component://docs/ir/README.md#导入完整性
func TestDeferredModuleProgress(t *testing.T) {
	f := Facts{Path: "app.ts", Imports: []Import{{Path: "./data"}}}
	g := moduleIndex(t, map[string]Facts{f.Path: f})
	site := ImportID{Path: f.Path}
	g.Scope.Resolution.DeferredImports = map[ImportID]string{site: "data.ts"}
	g.ResolveModule(f, 0, ModuleMatch{})
	findings := slices.Collect(g.Findings())
	if len(findings) != 1 || findings[0].DeferredImport != "./data" || findings[0].Module != ModuleDeferred || len(slices.Collect(g.MissingModules())) != 0 {
		t.Fatalf("deferred module: %+v", findings)
	}
	delete(g.Scope.Resolution.DeferredImports, site)
	g.ResolveModule(f, 0, ModuleMatch{})
	if got := slices.Collect(g.MissingModules()); !slices.Equal(got, []ImportID{site}) {
		t.Fatal(got)
	}
	g.Scope.Resolution.DeferredImports[site] = "data.ts"
	g.ResolveModule(f, 0, ModuleMatch{Documents: []string{"data.ts"}})
	if g.ModuleResolution(f.Path, 0).Status != ModuleResolved || len(slices.Collect(g.Findings())) != 0 {
		t.Fatal("loaded module retained a deferral")
	}
}
