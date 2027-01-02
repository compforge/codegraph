package frontend

import (
	"maps"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=A shorter route discovered after a cycle is already reachable
// updates its importers. Replaying a completed index yields the same depths.
// +link=component://docs/scheduler.md#反向查找调用者
func TestReferenceShortcut(t *testing.T) {
	files := map[string]ir.Facts{}
	add := func(name string, imports ...string) {
		f := ir.Facts{Path: name + ".ts", Language: "typescript"}
		for _, dep := range imports {
			f.Imports = append(f.Imports, ir.Import{Path: "./" + dep})
		}
		files[f.Path] = f
	}
	add("lib")
	add("a", "lib")
	add("b", "a")
	add("bridge", "b", "short", "app")
	add("app", "bridge")
	add("short", "lib")
	app := files["app.ts"]
	app.Calls = []ir.Call{{Name: "save"}, {Name: "save"}}
	app.References = []ir.Reference{{Name: "save"}, {Name: "load"}}
	files[app.Path] = app
	scope := ir.NewAnalysisScope(files)
	d := NewDependencies(&scope, ir.AdmittedModules(files), nil)
	index := NewReferenceIndex("typescript")
	got := map[string]int{}
	matches := 0
	propose := func(c ReferenceCandidate) {
		if c.ReverseDepth > 0 {
			got[c.Path] = c.ReverseDepth
		}
		if c.CallMatch {
			matches++
		}
	}
	s, err := index.Search(t.Context(), "lib.ts", ir.CallerDemand{Name: "save"}, propose)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"app.ts", "bridge.ts", "b.ts", "a.ts"} {
		if err := s.Add(t.Context(), d, files[name]); err != nil {
			t.Fatal(err)
		}
	}
	if got["app.ts"] != 5 || got["bridge.ts"] != 4 {
		t.Fatal(got)
	}
	if err := s.Add(t.Context(), d, files["short.ts"]); err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"a.ts": 2, "b.ts": 3, "short.ts": 2, "bridge.ts": 3, "app.ts": 4}
	if !maps.Equal(got, want) || matches != 1 {
		t.Fatal(got, matches)
	}
	clear(got)
	matches = 0
	if _, err := index.Search(t.Context(), "lib.ts", ir.CallerDemand{Name: "save"}, propose); err != nil || !maps.Equal(got, want) || matches != 1 {
		t.Fatal(got, matches, err)
	}
	// The index is shared across subjects, but distance and call spelling are not.
	clear(got)
	matches = 0
	if _, err := index.Search(t.Context(), "bridge.ts", ir.CallerDemand{Name: "load"}, propose); err != nil || got["app.ts"] != 2 || matches != 0 {
		t.Fatal(got, matches, err)
	}
}

// +case=Go siblings share the package distance even when scanned before
// the file that imports the target. Every importer remains a candidate.
// +link=component://docs/scheduler.md#反向查找调用者
func TestReferencePackageDepth(t *testing.T) {
	scope := ir.NewAnalysisScope(nil)
	scope.Resolution = scope.Resolution.WithGoModule("example.org/demo")
	d := NewDependencies(&scope, nil, nil)
	index := NewReferenceIndex("go")
	got := map[string]int{}
	propose := func(c ReferenceCandidate) { got[c.Path] = c.ReverseDepth }
	s, err := index.Search(t.Context(), "lib/api.go", ir.CallerDemand{Name: "Save"}, propose)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []ir.Facts{
		{Path: "lib/other.go"},
		{Path: "app/run.go", Imports: []ir.Import{{Path: "example.org/demo/service"}}},
		{Path: "service/sibling.go"},
		{Path: "service/user.go", Imports: []ir.Import{{Path: "example.org/demo/lib"}}},
		{Path: "service/more.go", Imports: []ir.Import{{Path: "example.org/demo/lib"}}},
	} {
		if err := s.Add(t.Context(), d, f); err != nil {
			t.Fatal(err)
		}
	}
	want := map[string]int{"lib/other.go": 1, "service/sibling.go": 2, "service/user.go": 2, "service/more.go": 2, "app/run.go": 3}
	if !maps.Equal(got, want) {
		t.Fatal(got)
	}
	clear(got)
	if _, err := index.Search(t.Context(), "lib/api.go", ir.CallerDemand{Name: "Save"}, propose); err != nil || !maps.Equal(got, want) {
		t.Fatal(got, err)
	}
}

// +case=A second public name opens a distinct path through the same
// barrel. A forwarding cycle must not hide it or replay it indefinitely.
// +link=component://docs/scheduler.md#按导出名追踪
func TestReferenceExportRoutes(t *testing.T) {
	x := NewReferenceIndex("typescript")
	x.documents = []string{"barrel.ts", "one.ts", "two.ts", "other.ts", "loop.ts"}
	x.incoming["lib.ts"] = []importer{
		{document: 0, imported: "save", exported: "a", use: forwardedName},
		{document: 0, imported: "save", exported: "b", use: forwardedName},
		{document: 0, imported: "load", exported: "c", use: forwardedName},
	}
	x.incoming["barrel.ts"] = []importer{
		{document: 1, imported: "a", use: localUse},
		{document: 2, imported: "b", use: localUse},
		{document: 3, imported: "c", use: localUse},
		{document: 4, use: forwardedWildcard},
	}
	x.incoming["loop.ts"] = []importer{{document: 0, use: forwardedWildcard}}
	got := map[string]int{}
	_, err := x.Search(t.Context(), "lib.ts", ir.CallerDemand{Name: "save", Exports: []string{"save"}}, func(c ReferenceCandidate) { got[c.Path] = c.ReverseDepth })
	if err != nil || !maps.Equal(got, map[string]int{"barrel.ts": 2, "one.ts": 3, "two.ts": 3, "loop.ts": 3}) {
		t.Fatalf("depths=%v err=%v", got, err)
	}
}

// +case=A shorter module route already reached app when a longer alias
// reveals a callback there. Only matching bindings carry that evidence.
// +link=component://docs/scheduler.md#按导出名追踪
func TestReferenceValueUse(t *testing.T) {
	x := NewReferenceIndex("typescript")
	x.documents = []string{"app.ts", "bridge.ts", "other.ts"}
	x.incoming["lib.ts"] = []importer{
		{document: 0},
		{document: 1, imported: "save", exported: "write", use: forwardedName},
		{document: 2, imported: "load", use: valueUse},
	}
	x.incoming["bridge.ts"] = []importer{{document: 0, imported: "write", use: valueUse}}
	uses := map[string]bool{}
	_, err := x.Search(t.Context(), "lib.ts", ir.CallerDemand{Name: "save", Exports: []string{"save"}}, func(c ReferenceCandidate) {
		if c.ValueUse {
			uses[c.Path] = true
		}
	})
	if err != nil || len(uses) != 1 || !uses["app.ts"] {
		t.Fatalf("value uses=%v err=%v", uses, err)
	}
}

// +case=Calling a provider can pass its result on. Calling the target
// directly must still stop the named route.
// +link=component://docs/scheduler.md#按导出名追踪
func TestReferenceReturnedCallback(t *testing.T) {
	x := NewReferenceIndex("typescript")
	x.documents = []string{"provider.ts", "app.ts", "direct.ts"}
	x.incoming["lib.ts"] = []importer{
		{document: 0, imported: "save", use: valueUse},
		{document: 2, imported: "save", use: localUse},
	}
	x.incoming["provider.ts"] = []importer{{document: 1, imported: "get", use: localUse}}
	uses := map[string]bool{}
	_, err := x.Search(t.Context(), "lib.ts", ir.CallerDemand{Name: "save", Exports: []string{"save"}}, func(c ReferenceCandidate) {
		if c.ValueUse {
			uses[c.Path] = true
		}
	})
	if err != nil || !maps.Equal(uses, map[string]bool{"provider.ts": true, "app.ts": true}) {
		t.Fatalf("value uses=%v err=%v", uses, err)
	}
}
