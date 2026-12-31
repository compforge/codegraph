package golang

import (
	"slices"
	"testing"
	"time"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=Only an admitted declaration in the same package view can
// shadow a predeclared name. A new preparation sees the new declaration.
// +link=component://docs/frontend/go.md#引用与类型线索
func TestPackageLookup(t *testing.T) {
	g := ir.NewSources(ir.AnalysisScope{})
	add := func(name, src string) {
		t.Helper()
		f, err := Extract(t.Context(), Facts{Path: name, Language: "go", Source: []byte(src)}, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		g.AddDocument(f)
	}
	const use = "func size(b []byte) int { return len(b) + cap(b) + max(1, 2) }"
	add("app.go", "package app; "+use)
	add("app_test.go", "package app; func check(b []byte) int { return len(b) + cap(b) }")
	add("other_test.go", "package app_test; "+use)
	add("nested/defs.go", "package app; func len([]byte) int { return 1 }")
	add("helper_test.go", "package app; func cap([]byte) int { return 2 }")
	add("box.go", "package app; type box struct{}; func (box) max(int, int) int { return 3 }")

	check := func(lookup packageLookup, file string, want ...string) {
		t.Helper()
		f := lookup.scope.Files[file]
		refs := lookup.references(f)
		var names []string
		for _, ref := range refs[len(f.References):] {
			names = append(names, ref.Name)
		}
		if !slices.Equal(names, want) {
			t.Fatalf("%s: promoted %v, want %v", file, names, want)
		}
	}
	before := newPackageLookup(&g.Scope)
	check(before, "app.go")
	check(before, "app_test.go", "cap")
	check(before, "other_test.go")
	if len(before.directories) != 1 || !slices.Equal(before.directories["."].names, []string{"app"}) {
		t.Fatal("lookup included unrelated directories or test packages", before.directories)
	}

	add("defs.go", "package app; func len([]byte) int { return 1 }")
	after := newPackageLookup(&g.Scope)
	check(after, "app.go", "len")
	check(after, "app_test.go", "len", "cap")
	check(after, "other_test.go")
	scope := g.Scope
	Prepare(&scope, []string{"app.go"})
	prepared := scope.Files["app.go"]
	link := prepared.Calls[0].CalleeReference
	if link != len(prepared.References) || link == 0 || prepared.References[link-1].Name != "len" {
		t.Fatalf("missing promoted len reference: %+v", prepared.Calls)
	}
	if g.Scope.Files["app.go"].Calls[0].CalleeReference != 0 || prepared.Calls[1].CalleeReference != 0 {
		t.Fatal("linked a builtin or modified cached calls")
	}
}
