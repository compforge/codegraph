package engine

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=The caller controls entry order, while the goal controls coverage.
// Repeated components, documents and shared dependencies are read only once.
// +link=component://docs/analysis.md#组件入口
func TestComponentEntryCoverage(t *testing.T) {
	files := map[string]string{
		"app/z.ts":     "import '../lib/work'",
		"app/a.ts":     "import '../lib/work'",
		"app/other.ts": "export const extra=1",
		"lib/work.ts":  "export const work=1",
		"cmd/run.ts":   "export function run(){}",
		"notes.md":     "notes",
	}
	roots := []analysis.Root{
		analysis.ComponentRoot("app"), analysis.DocumentRoot("notes.md"),
		analysis.ComponentRoot("cmd"), analysis.DocumentRoot("app/a.ts"), analysis.ComponentRoot("app"),
	}
	first := []string{"app/z.ts", "app/a.ts", "notes.md", "cmd/run.ts"}
	for _, tc := range []struct {
		goal  analysis.Goal
		extra []string
	}{
		{analysis.RootsOnly, nil},
		{analysis.Dependencies, []string{"lib/work.ts"}},
		{analysis.AllDocuments, []string{"app/other.ts", "lib/work.ts"}},
	} {
		components := []pkg.Component{
			{Root: "app", Entrypoints: []string{"app/z.ts", "app/a.ts", "app/z.ts"}},
			{Root: "cmd", Entrypoints: []string{"cmd/run.ts"}},
			{Root: "lib"},
		}
		s, src := dependencySession(t, files, components, Options{})
		components[0].Entrypoints[0] = "app/other.ts"
		_, r, err := s.Analyze(t.Context(), analysis.Request{Roots: roots, Goal: tc.goal})
		want := slices.Concat(first, tc.extra)
		if err != nil || r.Status != analysis.Complete || !slices.Equal(src.reads, want) {
			t.Fatalf("goal=%v reads=%v want=%v status=%s err=%v", tc.goal, src.reads, want, r.Status, err)
		}
	}
}

// +case=Component selection cannot escape the read scope, hide an absent
// entry or fall back to scanning every file when no entries were declared.
// +link=component://docs/analysis.md#组件入口
func TestComponentEntryValidationBeforeReads(t *testing.T) {
	files := map[string]string{"app/a.ts": "", "app/b.ts": "", "lib/a.ts": ""}
	components := []pkg.Component{
		{Root: "app", Entrypoints: []string{"app/a.ts", "app/b.ts"}},
		{Root: "lib"},
		{Root: "tools", Entrypoints: []string{"tools/run.ts"}},
	}
	s, src := dependencySession(t, files, components, Options{})
	for _, tc := range []struct {
		root    string
		scope   analysis.Scope
		message string
	}{
		{"app", analysis.Scope{Documents: []string{"app/a.ts"}}, "app/b.ts"},
		{"app", analysis.Scope{Components: []string{"lib"}}, "outside search scope"},
		{"tools", analysis.Scope{}, "tools/run.ts"},
		{"lib", analysis.Scope{}, "no declared entrypoints"},
		{"missing", analysis.Scope{}, "unknown component"},
	} {
		req := analysis.Request{Goal: analysis.AllDocuments, Scope: tc.scope, Roots: []analysis.Root{analysis.ComponentRoot(tc.root)}}
		g, r, err := s.Analyze(t.Context(), req)
		if err == nil || !strings.Contains(err.Error(), tc.message) || g != nil || r.Status != analysis.Failed || len(src.reads) != 0 {
			t.Fatalf("component %s: status=%s reads=%v err=%v", tc.root, r.Status, src.reads, err)
		}
		if tc.root == "tools" && !errors.Is(err, ErrDocumentNotFound) {
			t.Fatalf("missing entry: %v", err)
		}
	}
	// Merely supplying entry metadata should not force a read or restrict scope.
	_, _, err := s.Analyze(t.Context(), analysis.Request{Roots: []analysis.Root{analysis.DocumentRoot("lib/a.ts")}})
	if err != nil || !slices.Equal(src.reads, []string{"lib/a.ts"}) {
		t.Fatalf("reads=%v err=%v", src.reads, err)
	}
}

// +case=A parent cannot claim an entry from a child component, even if
// the parent is registered first. Metadata counts against the input budget.
// +link=component://docs/analysis.md#组件入口
func TestComponentEntryOwnership(t *testing.T) {
	for _, name := range []string{"app/sub/main.go", "sibling/main.go", "app/../run.go", "app\\run.go", ".", "app"} {
		components := []pkg.Component{{Root: "app", Entrypoints: []string{name}}, {Root: "app/sub"}}
		if _, err := NewBatch("revision", Options{Components: components}); err == nil {
			t.Errorf("accepted entry %q", name)
		}
	}
	opts := Options{Components: []pkg.Component{{Root: ".", Entrypoints: []string{"run.go"}}}, Resources: ResourcePolicy{MaxEvidence: 1}}
	if _, err := NewBatch("revision", opts); !errors.Is(err, ErrBuildBudget) {
		t.Fatalf("expected metadata budget error, got %v", err)
	}
}

// +case=Starting a component analysis at an ordinary Go file does not
// turn its functions into language-recognized runtime entrypoints.
// +link=component://docs/analysis.md#组件入口
func TestComponentEntryAndRuntimeEntry(t *testing.T) {
	files := map[string]string{"run.go": "package main\nfunc Run(){}", "main.go": "package main\nfunc main(){Run()}"}
	s, src := dependencySession(t, files, []pkg.Component{{Root: ".", Entrypoints: []string{"run.go"}}}, Options{})
	req := analysis.Request{Roots: []analysis.Root{analysis.ComponentRoot(".")}, Goal: analysis.Dependencies}
	g, _, err := s.Analyze(t.Context(), req)
	if err != nil || !slices.Equal(src.reads, []string{"run.go", "main.go"}) {
		t.Fatalf("reads=%v err=%v", src.reads, err)
	}
	run, main := g.Find("run.go", pkg.Function, "Run"), g.Find("main.go", pkg.Function, "main")
	if len(run) != 1 || run[0].Entrypoint || len(main) != 1 || !main[0].Entrypoint {
		t.Fatalf("run=%v main=%v", run, main)
	}
}
