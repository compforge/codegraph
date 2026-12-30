package ir

import "testing"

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
	r := Result{Gaps: []Gap{
		{Module: ModuleDynamic},
		{Code: "unresolved_import"},
		{Module: ModuleMissing, Path: "main", Span: Span{Start: 8}},
		{Module: ModuleMissing, Path: "other"},
	}}
	for path, offset := range r.MissingModules() {
		if path != "main" || offset != 8 {
			t.Fatalf("first missing module = %s at %d", path, offset)
		}
		return
	}
	t.Fatal("missing module was not reported")
}
