package ir

import (
	"testing"

	"github.com/compforge/codegraph/pkg"
)

func TestGoModuleContextSharedByOrganizationAndImports(t *testing.T) {
	original := ResolutionContext{GoModules: map[string]string{"nested": "example.org/child"}}
	normalized := original.WithGoModule("example.org/root")
	if original.GoModules["."] != "" {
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
		if got := normalized.GoPackage(tc.dir, "p"); got != tc.imported {
			t.Fatal(got)
		}
	}
	if _, ok := normalized.GoImportDir("example.org/root/nested/lib"); ok {
		t.Fatal("parent import crossed child module boundary")
	}
	override := ResolutionContext{GoModules: map[string]string{".": "example.org/explicit", "a": "example.org/short"}}.WithGoModule("example.org/ignored")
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
// +link=component://docs/engine.md#根据导入事实调度
func TestMissingModules(t *testing.T) {
	r := Result{Index: &Index{imports: map[string][]moduleResolution{"main": {
		{Status: ModuleDynamic},
		{Status: ModuleUnknown},
		{Status: ModuleMissing, Span: Span{Start: 8}},
		{Status: ModuleMissing, Span: Span{Start: 16}},
	}}}}
	for path, offset := range r.MissingModules() {
		if path != "main" || offset != 8 {
			t.Fatalf("first missing module = %s at %d", path, offset)
		}
		return
	}
	t.Fatal("missing module was not reported")
}

// +case=A statement is scored once. Its missing names remain separate
// findings, and resolving the module clears the previous score.
// +link=component://docs/engine.md#根据导入事实调度
func TestModuleProgress(t *testing.T) {
	f := Facts{Path: "app.ts", Imports: []Import{{Path: "./lib", Bindings: []ImportBinding{{Name: "foo"}, {Name: "bar"}}}}}
	x := NewIndex(map[string]Facts{f.Path: f})
	x.addModuleItems(f)
	r := Result{Index: x}
	x.ResolveModule(f, 0, 0)
	for _, item := range x.ModuleItems[f.Path] {
		x.RecordImportFailure(f.Path, item, Span{}, "module_not_loaded")
	}
	check := func(wantVotes, wantNames int) {
		t.Helper()
		var votes, modules, names int
		for range r.MissingModules() {
			votes++
		}
		for gap := range r.Findings() {
			if gap.Module == ModuleMissing {
				modules++
			}
			if gap.Code == "unresolved_import_binding" {
				names++
			}
		}
		if votes != wantVotes || modules != wantVotes || names != wantNames || len(r.Gaps) != 0 {
			t.Fatalf("votes=%d module findings=%d names=%d recorded=%v", votes, modules, names, r.Gaps)
		}
	}
	check(1, 2)
	x.ResolveModule(f, 0, 1)
	x.RecordImportFailure(f.Path, x.ModuleItems[f.Path][1], Span{}, "export_not_bound")
	check(0, 1)
	x.ResolveModule(f, 0, 1)
	check(0, 0)
}

// +case=An import contributes to callee priority only when both the direct
// call and the static module are missing. Resolving either clears the signal.
// +link=component://docs/engine.md#按声明查找直接调用
func TestMissingCalleeImports(t *testing.T) {
	f := Facts{Path: "main.ts", Imports: []Import{{
		Path: "./store", Span: Span{Start: 10, End: 42},
		Bindings: []ImportBinding{{Name: "save", ItemSpan: Span{Start: 18, End: 22}}},
	}}}
	x := NewIndex(map[string]Facts{f.Path: f})
	x.addModuleItems(f)
	caller := DeclarationRef(f.Path, 1)
	direct := ImportItemRef(f.Path, 0, 0)
	u := Use{UseSite: UseSite{Form: pkg.Calls, Owner: caller.Declaration, Direct: &direct}}
	u.Status = pkg.StatusUnresolved
	r := Result{Index: x, Uses: map[string][]Use{}}
	check := func(use Use, want int) {
		t.Helper()
		r.Uses[f.Path] = []Use{use}
		count := 0
		for path, start := range r.MissingCalleeImports(caller) {
			if path != f.Path || start != 10 {
				t.Fatalf("expected statement position, got %q at %d", path, start)
			}
			count++
		}
		if count != want {
			t.Fatalf("got %d sites, want %d for %+v", count, want, use)
		}
	}
	check(u, 0)
	x.ResolveModule(f, 0, 0)
	check(u, 1)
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
	x.ResolveModule(f, 0, 1)
	x.RecordImportFailure(f.Path, x.ModuleItems[f.Path][0], Span{}, "missing_export")
	check(u, 0)
}
