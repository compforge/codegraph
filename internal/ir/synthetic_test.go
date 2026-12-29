package ir

import (
	"testing"

	"github.com/compforge/codegraph/pkg"
)

// +case=Display qualification changes independently of language, kind,
// anchor and local name. Synthetic source items have separate domains.
// +link=component://docs/resource.md#结构化身份与图-id
func TestSyntheticKeys(t *testing.T) {
	module := NamespaceKey{"python", pkg.Module, "lib/a.py", "a"}
	first, qualified := module.Entity("a"), module.Entity("lib.a")
	if first.Ref != qualified.Ref || first.QualifiedName == qualified.QualifiedName {
		t.Fatal(first, qualified)
	}
	seen := map[string]bool{}
	check := func(r Ref) {
		t.Helper()
		key := r.SyntheticKey()
		if key == "" || seen[key] {
			t.Fatalf("missing or repeated synthetic key %q", key)
		}
		seen[key] = true
	}
	for _, key := range []NamespaceKey{
		module, {"python", pkg.Package, "lib/a.py", "a"},
		{"other", pkg.Module, "lib/a.py", "a"}, {"python", pkg.Module, "lib/a.pyi", "a"},
		{"python", pkg.Module, "lib/a.py", "ab"}, {"python", pkg.Module, "lib/a.pya", "b"},
	} {
		check(key.Entity(key.Name).Ref)
	}
	const path = "src/a:0.ts"
	check(ImportItemRef(path, 0, -1))
	check(ImportItemRef(path, 0, 0))
	check(ImportItemRef(path, 1, 0))
	check(ExportItemRef(path, 0))
	check(ExportItemRef(path, 1))
	check(PropertySite{SourceLocation: SourceLocation{Path: path}}.Ref())
}
