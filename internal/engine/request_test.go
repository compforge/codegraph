package engine

import (
	"errors"
	"slices"
	"testing"

	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=An entry document starts both dependency discovery and exhaustive coverage.
// Only exhaustive coverage includes unreachable files, and neither leaves the component.
// +link=component://docs/analysis.md#选择分析目标
func TestSessionCoverageFromSameRoot(t *testing.T) {
	files := map[string]string{
		"app/start.ts":    "import './lib'",
		"app/lib.ts":      "export const x=1",
		"app/extra.ts":    "export const y=2",
		"app/sub/main.ts": "export const z=3",
	}
	components := []pkg.Component{{Root: "app"}, {Root: "app/sub"}}
	root := analysis.DocumentRoot("app/start.ts")
	for _, tc := range []struct {
		goal  analysis.Goal
		reads []string
	}{
		{analysis.RootsOnly, []string{"app/start.ts"}},
		{analysis.Dependencies, []string{"app/start.ts", "app/lib.ts"}},
		{analysis.AllDocuments, []string{"app/start.ts", "app/extra.ts", "app/lib.ts"}},
	} {
		s, src := dependencySession(t, files, components, Options{})
		req := analysis.Request{Scope: analysis.Scope{Components: []string{"app"}}, Roots: []analysis.Root{root, root}, Goal: tc.goal}
		_, r, err := s.Analyze(t.Context(), req)
		if err != nil || r.Status != analysis.Complete || !slices.Equal(src.reads, tc.reads) {
			t.Fatalf("goal %v: reads=%v, want %v, status=%s err=%v", tc.goal, src.reads, tc.reads, r.Status, err)
		}
	}
}

// +case=Physical subtrees include nested components. Ownership, exact documents
// and session limits independently narrow coverage without matching path prefixes.
// +link=component://docs/analysis.md#同一快照上的多次请求
func TestDirectoryScope(t *testing.T) {
	files := map[string]string{
		"app/a.ts": "", "app/sub/b.ts": "", "app2/c.ts": "", "lib/d.ts": "", "other.ts": "",
	}
	components := []pkg.Component{{Root: "app"}, {Root: "app/sub"}}
	for _, tc := range []struct {
		scope analysis.Scope
		want  []string
	}{
		{analysis.Scope{Directories: []string{"app", "lib", "app/sub"}}, []string{"app/a.ts", "app/sub/b.ts", "lib/d.ts"}},
		{analysis.Scope{Directories: []string{"."}}, []string{"app/a.ts", "app/sub/b.ts", "app2/c.ts", "lib/d.ts"}},
		{analysis.Scope{Directories: []string{"app"}, Components: []string{"app"}, Documents: []string{"app/sub/b.ts", "app/a.ts", "app2/c.ts"}}, []string{"app/a.ts"}},
		{analysis.Scope{Directories: []string{"app"}, Documents: []string{"lib/d.ts"}}, nil},
	} {
		s, src := dependencySession(t, files, components, Options{Scope: []string{"app", "app2", "lib"}})
		_, r, err := s.Analyze(t.Context(), analysis.Request{Goal: analysis.AllDocuments, Scope: tc.scope})
		if err != nil || r.Status != analysis.Complete || !slices.Equal(src.reads, tc.want) || !slices.Equal(r.Documents, tc.want) {
			t.Fatalf("scope %+v reads=%v documents=%v want=%v err=%v", tc.scope, src.reads, r.Documents, tc.want, err)
		}
	}
}

// +case=Root priority orders partial publications without changing the remaining coverage.
// +link=component://docs/analysis.md#分批发布
func TestAllDocumentsPriorityBudget(t *testing.T) {
	s, src := dependencySession(t, map[string]string{"a.ts": "", "b.ts": "", "c.ts": "", "d.ts": ""}, nil, Options{MaxDocuments: 2})
	req := analysis.Request{Goal: analysis.AllDocuments, Roots: []analysis.Root{
		analysis.DocumentRoot("d.ts"), analysis.DocumentRoot("c.ts"), analysis.DocumentRoot("d.ts"),
	}}
	g, r, err := s.Analyze(t.Context(), req)
	if !errors.Is(err, ErrBuildBudget) || g == nil || r.Status != analysis.Partial ||
		!slices.Equal(src.reads, []string{"d.ts", "c.ts"}) || !slices.Equal(r.Pending, []string{"a.ts", "b.ts"}) {
		t.Fatalf("reads=%v pending=%v status=%s err=%v", src.reads, r.Pending, r.Status, err)
	}
}
