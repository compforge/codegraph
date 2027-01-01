package scheduler

import (
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=Only scoped import sites can move a document. A confirmed reverse
// path promotes aliased importers, even when the name was unavailable.
// +link=component://docs/scheduler.md#反向查找调用者
func TestCallerScan(t *testing.T) {
	paths := []string{"a.ts", "b.ts", "lib/entry.ts", "lib/save.ts", "x.ts", "y.ts", "z.ts"}
	imports := map[ir.ImportKey]ir.ImportResolution{
		{Document: "a.ts"}:            {Targets: []string{"lib/excluded.ts"}, ImportedNames: []string{"save"}},
		{Document: "excluded.ts"}:     {Targets: []string{"lib/save.ts"}, ImportedNames: []string{"save"}},
		{Document: "x.ts"}:            {Targets: []string{"lib/save.ts"}},
		{Document: "y.ts"}:            {Targets: []string{"lib/entry.ts"}},
		{Document: "y.ts", Start: 10}: {Targets: []string{"lib/entry.ts"}},
		{Document: "z.ts"}:            {Targets: []string{"lib/entry.ts"}, ImportedNames: []string{"save"}},
		{Document: "lib/entry.ts"}:    {Targets: []string{"y.ts"}},
	}
	scan, err := NewCallerScan(t.Context(), paths, nil, "lib/save.ts", "save", imports)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"z.ts", "x.ts", "lib/entry.ts", "a.ts", "b.ts", "lib/save.ts", "y.ts"}
	if got := scan.Pending(); !slices.Equal(got, want) {
		t.Fatalf("initial order %v", got)
	}
	for _, name := range []string{"z.ts", "x.ts", "lib/entry.ts", "y.ts", "a.ts", "b.ts", "lib/save.ts"} {
		if got := scan.Next(); got != name {
			t.Fatalf("got %q, want %q", got, name)
		}
		scan.Follow(name)
		scan.Follow(name)
		pending := scan.Pending()
		if pending[0] != name || scan.Next() != name {
			t.Fatalf("lost in-flight path %q: %v", name, pending)
		}
		pending[0] = "changed"
		scan.Commit()
	}
	if left := scan.Pending(); len(left) != 0 {
		t.Fatalf("unvisited documents %v", left)
	}
}

// +case=The declaration's sibling directories share priority. Directory
// boundaries matter, and explicit entries precede this locality hint.
// +link=component://docs/scheduler.md#反向查找调用者
func TestCallerDirectoryOrder(t *testing.T) {
	paths := []string{"a.ts", "pkg/a.ts", "pkg/src/api/a.ts", "pkg/src/lib/z.ts", "pkg/src-old/b.ts", "start.ts"}
	scan, err := NewCallerScan(t.Context(), paths, []string{"start.ts"}, "pkg/src/lib/z.ts", "save", nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"start.ts", "pkg/src/api/a.ts", "pkg/src/lib/z.ts", "pkg/a.ts", "pkg/src-old/b.ts", "a.ts"}
	if got := scan.Pending(); !slices.Equal(got, want) {
		t.Fatalf("order=%v", got)
	}
}
