package engine

import (
	"context"
	"errors"
	"io/fs"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/backend/graph"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=A mention alone can propose a caller before any public graph exists.
// +link=component://docs/scheduler.md#反向查找调用者
func TestCallersBeforePublication(t *testing.T) {
	ctx := t.Context()
	const target = "function skip(){} function save(){}"
	s, _ := dependencySession(t, map[string]string{
		"target.ts": target,
		"caller.ts": "function run(){ save() }",
		"a.ts":      "function other(){ skip() }",
	}, nil, Options{Level: analysis.O1})
	b, err := s.config.newBatch()
	if err != nil {
		t.Fatal(err)
	}
	req := analysis.Request{Goal: analysis.Callers, Roots: []analysis.Root{analysis.SymbolRoot("target.ts", strings.Index(target, "save")+1)}}
	e, err := s.newEvaluator(ctx, req, b)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.solveBatch(ctx); err != nil {
		t.Fatal(err)
	}
	if err := e.indexCallers(ctx); err != nil {
		t.Fatal(err)
	}
	if got := e.schedule.Pending(); !slices.Equal(got, []string{"target.ts", "caller.ts"}) {
		t.Fatalf("pending before first publication = %v", got)
	}
}

// +case=Both directions publish the selected declaration or fail without a public ID.
// +link=component://docs/analysis.md#按声明查找直接调用
func TestCallSubjectProjection(t *testing.T) {
	const text = "class A { save(){} } class B { save(){} }"
	files := map[string]string{"lib.ts": text}
	offset := strings.LastIndex(text, "save")
	roots := []analysis.Root{analysis.SymbolRoot("lib.ts", offset+1)}
	s, _ := dependencySession(t, files, nil, Options{})
	excluded, _ := dependencySession(t, files, nil, Options{Admission: &AdmissionPolicy{NodeKinds: []pkg.NodeKind{}}})
	var id string
	for _, goal := range []analysis.Goal{analysis.Callers, analysis.Callees} {
		req := analysis.Request{Goal: goal, Roots: roots}
		g, r, err := s.Analyze(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		n, ok := g.Node(r.SubjectID)
		if !ok || n.NameLocation == nil || n.NameLocation.StartByte != offset || (id != "" && r.SubjectID != id) {
			t.Fatalf("%v subject = %q, location = %v, previous = %q", goal, r.SubjectID, n.NameLocation, id)
		}
		id = r.SubjectID
		g, r, err = excluded.Analyze(t.Context(), req)
		if err == nil || !strings.Contains(err.Error(), "was not published") || g != nil || r.SubjectID != "" || r.Status != analysis.Failed {
			t.Fatalf("%v excluded subject = %q, status = %s, err = %v", goal, r.SubjectID, r.Status, err)
		}
	}
}

// +case=Every importer of a Go package contributes callers, including a sibling.
// +link=component://docs/scheduler.md#反向查找调用者
func TestSessionCallersGo(t *testing.T) {
	files := map[string]string{
		"go.mod":       "module example.org/demo\n",
		"store/lib.go": "package store\nfunc Save(){}",
		"store/run.go": "package store\nfunc Run(){ Save() }",
		"a/use.go":     "package a\nimport s \"example.org/demo/store\"\nfunc Use(){ s.Save() }",
		"b/use.go":     "package b\nimport \"example.org/demo/store\"\nfunc Use(){ store.Save() }",
		"other/lib.go": "package other\nfunc Save(){}",
		"other/lib.py": "def Save(): pass",
	}
	s, src := dependencySession(t, files, nil, Options{})
	g, r, err := s.Analyze(t.Context(), analysis.Request{Goal: analysis.Callers, Roots: []analysis.Root{analysis.SymbolRoot("store/lib.go", strings.Index(files["store/lib.go"], "Save"))}})
	if err != nil || r.Status != analysis.Complete || slices.Contains(r.Documents, "other/lib.go") || slices.Contains(src.reads, "other/lib.py") {
		t.Fatalf("status=%s documents=%v reads=%v error=%v", r.Status, r.Documents, src.reads, err)
	}
	full, _, err := s.Analyze(t.Context(), analysis.Request{Goal: analysis.All})
	if err != nil {
		t.Fatal(err)
	}
	got, want := g.RelationsTo(r.SubjectID, pkg.Calls), full.RelationsTo(r.SubjectID, pkg.Calls)
	if len(got) != 3 || !reflect.DeepEqual(got, want) {
		t.Fatalf("callers=%+v full=%+v", got, want)
	}
}

// +case=Reuse coverage across declarations even if the fact cache cannot
// hold the scanned files. Changing visible components needs a fresh search.
// +link=component://docs/analysis.md#按声明查找调用者
func TestSessionCallersScope(t *testing.T) {
	files := map[string]string{
		"lib/api.ts":    "export function save(){}; export function load(){}",
		"app/run.ts":    "import {save as write} from '../lib/api'; export function run(){ write() }",
		"app/unused.ts": "export function noop(){}",
		"other/run.ts":  "import {save} from '../lib/api'; export function run(){ save() }",
	}
	cache, err := NewExtractionCache(1, 1024)
	if err != nil {
		t.Fatal(err)
	}
	s, src := dependencySession(t, files, []pkg.Component{{Root: "lib"}, {Root: "app"}, {Root: "other"}}, Options{ExtractionCache: cache})
	query := func(name string, count int, scope analysis.Scope) {
		t.Helper()
		src.reads = nil
		req := analysis.Request{Scope: scope, Goal: analysis.Callers, Roots: []analysis.Root{analysis.SymbolRoot("lib/api.ts", strings.Index(files["lib/api.ts"], name))}}
		g, r, err := s.Analyze(t.Context(), req)
		if err != nil || r.Status != analysis.Complete || len(r.Unindexed) > 0 || len(g.RelationsTo(r.SubjectID, pkg.Calls)) != count || slices.Contains(r.Documents, "app/unused.ts") {
			t.Fatalf("name=%s status=%s documents=%v reads=%v err=%v", name, r.Status, r.Documents, src.reads, err)
		}
	}
	query("save", 1, analysis.Scope{Components: []string{"app", "lib"}})
	if slices.Contains(src.reads, "other/run.ts") || !slices.Contains(src.reads, "app/unused.ts") {
		t.Fatalf("cold reads %v", src.reads)
	}
	query("load", 0, analysis.Scope{Directories: []string{"lib", "app"}})
	if slices.Contains(src.reads, "app/unused.ts") {
		t.Fatalf("rescanned %v", src.reads)
	}
	query("save", 2, analysis.Scope{})
	query("save", 1, analysis.Scope{Directories: []string{"lib", "other"}})
	if slices.Contains(src.reads, "app/run.ts") || slices.Contains(src.reads, "app/unused.ts") {
		t.Fatalf("out-of-scope reads %v", src.reads)
	}
	query("save", 0, analysis.Scope{Components: []string{"lib"}})
}

// +case=Only a finished scan can support an empty caller result.
// +link=component://docs/analysis.md#按声明查找调用者
func TestSessionCallersInterruption(t *testing.T) {
	files := map[string]string{"a.ts": "export function save(){}", "z.ts": "import {save} from './a'; function run(){save()}"}
	for _, tc := range []struct {
		name  string
		opts  Options
		cause error
	}{
		{"cancel", Options{}, context.Canceled},
		{"missing", Options{}, fs.ErrNotExist},
		{"documents", Options{MaxDocuments: 1}, ErrBuildBudget},
		{"bytes", Options{MaxSourceBytes: int64(len(files["a.ts"]))}, ErrBuildBudget},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, src := dependencySession(t, files, nil, tc.opts)
			missing := src.files["z.ts"]
			if tc.name == "missing" {
				delete(src.files, "z.ts")
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			req := analysis.Request{Goal: analysis.Callers, Roots: []analysis.Root{analysis.SymbolRoot("a.ts", strings.Index(files["a.ts"], "save"))}}
			var first *graph.Graph
			publish := func(g *graph.Graph, r analysis.Report) {
				first = g
				if r.Status != analysis.Partial || !slices.Equal(src.reads, []string{"a.ts"}) || len(r.Unindexed) == 0 {
					t.Fatalf("first=%+v reads=%v", r, src.reads)
				}
				r.Unindexed[len(r.Unindexed)-1] = "modified"
				if tc.name == "cancel" {
					cancel()
				}
			}
			g, r, err := s.Stream(ctx, req, publish)
			if !errors.Is(err, tc.cause) || g == nil || g != first || r.SubjectID == "" || r.Status != analysis.Partial || !slices.Contains(r.Unindexed, "z.ts") || s.references != nil {
				t.Fatalf("status=%s unindexed=%v error=%v", r.Status, r.Unindexed, err)
			}
			if c := r.Coverage(); c.Status != analysis.Partial || c.Goal != analysis.Callers || c.Unindexed != len(r.Unindexed) || c.Documents != 1 {
				t.Fatalf("interrupted search: %+v", c)
			}
			if tc.name == "missing" {
				src.files["z.ts"] = missing
				g, r, err = s.Analyze(t.Context(), req)
				if err != nil || r.Status != analysis.Complete || len(g.RelationsTo(r.SubjectID, pkg.Calls)) != 1 {
					t.Fatalf("retry=%+v error=%v", r, err)
				}
			}
		})
	}
}

// +case=Index-only paths and late explicit roots share one material budget.
// +link=component://docs/analysis.md#按声明查找调用者
func TestSessionCallersExtraRootBudget(t *testing.T) {
	files := map[string]string{"a.ts": "export function save(){}", "b.ts": "export function other(){}", "extra.py": "pass"}
	s, src := dependencySession(t, files, nil, Options{MaxDocuments: 2})
	g, r, err := s.Analyze(t.Context(), analysis.Request{
		Goal: analysis.Callers, Roots: []analysis.Root{analysis.SymbolRoot("a.ts", strings.Index(files["a.ts"], "save")), analysis.DocumentRoot("extra.py")},
	})
	if !errors.Is(err, ErrBuildBudget) || g == nil || r.Status != analysis.Partial || !slices.Equal(r.Pending, []string{"extra.py"}) || len(r.Unindexed) > 0 || slices.Contains(src.reads, "extra.py") {
		t.Fatalf("reads=%v pending=%v unindexed=%v err=%v", src.reads, r.Pending, r.Unindexed, err)
	}
}

// +case=A failed later scan cannot erase a confirmed call or promote a
// partial index. A retry must still find the previously unread caller.
// +link=component://docs/analysis.md#按声明查找调用者
func TestSessionCallersPublishBeforeScanEnds(t *testing.T) {
	files := map[string]string{
		"a.ts": "export function save(){}",
		"b.ts": "import {save} from './a'; export function run(){save()}",
		"z.ts": "import {save} from './a'; export function more(){save()}",
	}
	req := analysis.Request{Goal: analysis.Callers, Roots: []analysis.Root{analysis.SymbolRoot("a.ts", strings.Index(files["a.ts"], "save"))}, Level: analysis.O1}
	for _, tc := range []struct {
		name  string
		opts  Options
		cause error
	}{
		{"missing", Options{}, fs.ErrNotExist},
		{"cancel", Options{}, context.Canceled},
		{"documents", Options{MaxDocuments: 2}, ErrBuildBudget},
		{"bytes", Options{MaxSourceBytes: int64(len(files["a.ts"]) + len(files["b.ts"]))}, ErrBuildBudget},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, src := dependencySession(t, files, nil, tc.opts)
			last := src.files["z.ts"]
			if tc.name == "missing" {
				delete(src.files, "z.ts")
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var published *graph.Graph
			g, r, err := s.Stream(ctx, req, func(g *graph.Graph, r analysis.Report) {
				if len(g.RelationsTo(r.SubjectID, pkg.Calls)) == 0 {
					return
				}
				if !slices.Equal(src.reads, []string{"a.ts", "b.ts"}) || r.Status != analysis.Partial || !slices.Equal(r.Unindexed, []string{"z.ts"}) {
					t.Fatalf("premature scan reads=%v status=%s unindexed=%v", src.reads, r.Status, r.Unindexed)
				}
				published = g
				if tc.name == "cancel" {
					cancel()
				}
			})
			if !errors.Is(err, tc.cause) || published == nil || g != published || r.Status != analysis.Partial || !slices.Equal(r.Unindexed, []string{"z.ts"}) || len(g.RelationsTo(r.SubjectID, pkg.Calls)) != 1 || s.references != nil {
				t.Fatalf("reads=%v status=%s unindexed=%v err=%v", src.reads, r.Status, r.Unindexed, err)
			}
			if tc.name == "missing" {
				src.files["z.ts"] = last
				complete, report, err := s.Analyze(t.Context(), req)
				if err != nil || report.Status != analysis.Complete || len(complete.RelationsTo(report.SubjectID, pkg.Calls)) != 2 || len(g.RelationsTo(r.SubjectID, pkg.Calls)) != 1 {
					t.Fatalf("retry status=%s err=%v", report.Status, err)
				}
			}
		})
	}
}

// +case=Unselected scan inputs leave names and paths in the index without
// retaining raw facts. Repeated queries reuse the completed search.
// +link=component://docs/resource.md#文档顺序与资源开销
func TestSessionCallersScanCache(t *testing.T) {
	files := map[string]string{
		"a.ts": "export function save(){}",
		"b.ts": "import {save} from './a'; export function run(){save()}",
		"c.ts": "export function idle(){}",
	}
	cache, err := NewExtractionCache(3, 1024)
	if err != nil {
		t.Fatal(err)
	}
	s, src := dependencySession(t, files, nil, Options{ExtractionCache: cache})
	req := analysis.Request{Goal: analysis.Callers, Roots: []analysis.Root{analysis.SymbolRoot("a.ts", strings.Index(files["a.ts"], "save"))}}
	for i := 0; i < 2; i++ {
		src.reads = nil
		g, r, err := s.Analyze(t.Context(), req)
		if err != nil || r.Status != analysis.Complete || len(g.RelationsTo(r.SubjectID, pkg.Calls)) != 1 || len(r.Unindexed) != 0 {
			t.Fatalf("query %d status=%s err=%v", i, r.Status, err)
		}
		if (i == 0 && len(src.reads) != 3) || (i == 1 && len(src.reads) != 0) {
			t.Fatalf("query %d reads=%v", i, src.reads)
		}
		for name, doc := range src.files {
			if _, cached := cache.get(doc.Key()); cached != (name != "c.ts") {
				t.Fatalf("%s cached=%t", name, cached)
			}
		}
	}
}

// +case=An eligible entry can expose a caller before unrelated files. Canceling
// then returns the published edge but never installs an incomplete index.
// +link=component://docs/scheduler.md#反向查找调用者
func TestCallerEntryPriority(t *testing.T) {
	files := map[string]string{
		"lib/api.ts":     "export function save(){}",
		"a/other.ts":     "export function unrelated(){}",
		"a/more.ts":      "import {save} from '../lib/api'; export function more(){save()}",
		"z/start.ts":     "import {save} from '../lib/api'; export function start(){save()}",
		"z/tool.py":      "pass",
		"outside/run.ts": "import {save} from '../lib/api'; export function run(){save()}",
	}
	components := []pkg.Component{
		{Root: "z", Entrypoints: []string{"z/tool.py", "z/start.ts", "z/start.ts"}},
		{Root: "outside", Entrypoints: []string{"outside/run.ts"}},
		{Root: "lib"}, {Root: "a"},
	}
	s, src := dependencySession(t, files, components, Options{})
	req := analysis.Request{
		Scope: analysis.Scope{Components: []string{"z", "a", "lib"}},
		Roots: []analysis.Root{analysis.SymbolRoot("lib/api.ts", strings.Index(files["lib/api.ts"], "save"))},
		Goal:  analysis.Callers,
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	g, r, err := s.Stream(ctx, req, func(g *graph.Graph, r analysis.Report) {
		if len(g.RelationsTo(r.SubjectID, pkg.Calls)) > 0 {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) || r.Status != analysis.Partial || g == nil ||
		len(g.RelationsTo(r.SubjectID, pkg.Calls)) != 1 || s.references != nil ||
		!slices.Equal(src.reads, []string{"lib/api.ts", "z/start.ts"}) || !slices.Contains(r.Unindexed, "a/more.ts") {
		t.Fatalf("early reads=%v unindexed=%v status=%v err=%v", src.reads, r.Unindexed, r.Status, err)
	}

	full, report, err := s.Analyze(t.Context(), req)
	if err != nil || report.Status != analysis.Complete || len(full.RelationsTo(report.SubjectID, pkg.Calls)) != 2 ||
		!slices.Equal(src.reads, []string{"lib/api.ts", "z/start.ts", "a/more.ts", "a/other.ts"}) {
		t.Fatalf("complete reads=%v status=%v err=%v", src.reads, report.Status, err)
	}
	src.reads = nil
	cached, r, err := s.Analyze(t.Context(), req)
	if err != nil || r.Status != analysis.Complete || len(src.reads) > 0 ||
		!reflect.DeepEqual(cached.RelationsTo(r.SubjectID, pkg.Calls), full.RelationsTo(report.SubjectID, pkg.Calls)) {
		t.Fatalf("cached reads=%v status=%v err=%v", src.reads, r.Status, err)
	}
}

// +case=Manifests precede entries, entries respect component and declaration
// order, and an unrelated entry is never a reason to compile that document.
// +link=component://docs/scheduler.md#反向查找调用者
func TestCallerScanOrder(t *testing.T) {
	files := map[string]string{
		"api.ts":     "export function save(){}",
		"a/first.ts": "export const a=1", "a/second.ts": "export const b=2",
		"z/run.ts": "export const c=3", "package.json": "{}",
		"0.ts": "import {save} from './api'; export function run(){save()}",
	}
	components := []pkg.Component{
		{Root: "z", Entrypoints: []string{"z/run.ts"}},
		{Root: "a", Entrypoints: []string{"a/second.ts", "a/missing.ts", "a/first.ts"}},
	}
	s, src := dependencySession(t, files, components, Options{})
	req := analysis.Request{Goal: analysis.Callers, Roots: []analysis.Root{analysis.SymbolRoot("api.ts", strings.Index(files["api.ts"], "save"))}}
	g, r, err := s.Analyze(t.Context(), req)
	want := []string{"api.ts", "package.json", "a/second.ts", "a/first.ts", "z/run.ts", "0.ts"}
	if err != nil || r.Status != analysis.Complete || len(g.RelationsTo(r.SubjectID, pkg.Calls)) != 1 ||
		!slices.Equal(src.reads, want) || !slices.Equal(r.Documents, []string{"0.ts", "api.ts", "package.json"}) {
		t.Fatalf("scan reads=%v compiled=%v status=%v err=%v", src.reads, r.Documents, r.Status, err)
	}
}

// +case=A late re-export connects several previously scanned importers at
// once. Publish the nearer caller first, then solve the remaining importers
// using already charged documents even when no new reads are possible.
// +link=component://docs/scheduler.md#反向查找调用者
func TestCallerDistance(t *testing.T) {
	files := map[string]string{
		"lib.ts": "export function save(){}",
		"a.ts":   "import {write} from './c'; export function far(){write()}",
		"b.ts":   "import {write} from './y'; export function near(){write()}",
		"c.ts":   "export {write} from './y'",
		"y.ts":   "import {save} from './lib'; export {save as write} from './lib'; export function direct(){save()}",
		"x.ts":   "export const unused=1",
		"z.ts":   "export function unrelated(){}",
	}
	req := analysis.Request{Goal: analysis.Callers, Roots: []analysis.Root{analysis.SymbolRoot("lib.ts", strings.Index(files["lib.ts"], "save"))}}
	limited, _ := dependencySession(t, files, nil, Options{MaxDocuments: 6})
	var batches [][]string
	g, r, err := limited.Stream(t.Context(), req, func(_ *graph.Graph, r analysis.Report) {
		batches = append(batches, r.Documents)
	})
	if len(batches) < 2 || !slices.Equal(batches[1], []string{"b.ts", "lib.ts", "y.ts"}) {
		t.Fatalf("expected the nearer caller first, got %v", batches)
	}
	if !errors.Is(err, ErrBuildBudget) || r.Status != analysis.Partial || !slices.Equal(r.Unindexed, []string{"z.ts"}) {
		t.Fatalf("status=%s unindexed=%v err=%v", r.Status, r.Unindexed, err)
	}
	if calls := g.RelationsTo(r.SubjectID, pkg.Calls); len(calls) != 3 || !slices.Equal(r.Documents, []string{"a.ts", "b.ts", "c.ts", "lib.ts", "y.ts"}) {
		t.Fatalf("documents=%v pending=%v calls=%d", r.Documents, r.Pending, len(calls))
	}
	s, _ := dependencySession(t, files, nil, Options{})
	all, _, err := s.Analyze(t.Context(), analysis.Request{Goal: analysis.All})
	if err != nil {
		t.Fatal(err)
	}
	want := all.RelationsTo(r.SubjectID, pkg.Calls)
	if len(want) != 3 {
		t.Fatalf("exhaustive callers=%v", want)
	}
	for _, mode := range []string{"cold", "cached"} {
		g, r, err := s.Analyze(t.Context(), req)
		if err != nil || r.Status != analysis.Complete || !reflect.DeepEqual(g.RelationsTo(r.SubjectID, pkg.Calls), want) {
			t.Fatalf("%s documents=%v status=%s err=%v", mode, r.Documents, r.Status, err)
		}
	}
}

// +case=A workspace entry re-exports the subject under a new name.
// A tiny budget reaches its importer before scanning unrelated source.
// +link=component://docs/scheduler.md#反向查找调用者
func TestCallerWorkspaceEntry(t *testing.T) {
	files := map[string]string{
		"lib/api.ts":    "export function save(){}",
		"lib/public.ts": "export {save as write} from './api'; export {other} from './other'",
		"lib/other.ts":  "export function other(){}",
		"z/run.ts":      "import {write as put} from 'library'; export function run(){put()}",
		"a/idle.ts":     "export function idle(){}",
		"a/legacy.ts":   "import {save} from '../lib/api'; export function legacy(){save()}",
	}
	facts := extractTestFacts(t, newTestExtractor(t, nil), "z/run.ts", files["z/run.ts"])
	opts := Options{Imports: []ImportResolution{{Document: "z/run.ts", Import: facts.Imports[0], Targets: []string{"lib/public.ts"}, Confidence: pkg.Exact}}}
	request := func(file, name string) analysis.Request {
		return analysis.Request{Goal: analysis.Callers, Level: analysis.O1, Roots: []analysis.Root{analysis.SymbolRoot(file, strings.Index(files[file], name))}}
	}
	req := request("lib/api.ts", "save")
	limited := opts
	limited.MaxDocuments = 3
	s, src := dependencySession(t, files, nil, limited)
	g, r, err := s.Analyze(t.Context(), req)
	if !errors.Is(err, ErrBuildBudget) || r.Status != analysis.Partial || s.references != nil || !slices.Equal(src.reads, []string{"lib/api.ts", "lib/public.ts", "z/run.ts"}) {
		t.Fatalf("early status=%s reads=%v pending=%v unindexed=%v error=%v", r.Status, src.reads, r.Pending, r.Unindexed, err)
	}
	if calls := g.RelationsTo(r.SubjectID, pkg.Calls); len(calls) != 1 || calls[0].Location.Path != "z/run.ts" || !slices.Contains(r.Unindexed, "a/idle.ts") {
		t.Fatalf("early calls=%v unindexed=%v", calls, r.Unindexed)
	}
	s, src = dependencySession(t, files, nil, opts)
	g, r, err = s.Analyze(t.Context(), req)
	if err != nil || r.Status != analysis.Complete || len(g.RelationsTo(r.SubjectID, pkg.Calls)) != 2 || !slices.Contains(src.reads, "a/idle.ts") {
		t.Fatalf("complete status=%s reads=%v error=%v", r.Status, src.reads, err)
	}
	// A different subject would have a different cold order. The index is
	// reusable because the visible set has not changed.
	index := s.references
	src.reads = nil
	g, r, err = s.Analyze(t.Context(), request("z/run.ts", "run"))
	if err != nil || r.Status != analysis.Complete || index == nil || s.references != index || slices.Contains(src.reads, "a/idle.ts") || len(g.RelationsTo(r.SubjectID, pkg.Calls)) != 0 {
		t.Fatalf("changed subject status=%s reads=%v error=%v", r.Status, src.reads, err)
	}
}

// +case=Supplied import names guide scanning even if the caller later
// mutates its input. A stale hint cannot publish a call or skip the fallback.
// +link=component://docs/scheduler.md#反向查找调用者
func TestCallerImportHints(t *testing.T) {
	files := map[string]string{
		"lib/api.ts": "export function save(){}",
		"a/idle.ts":  "export function idle(){}",
		"b/stale.ts": "export function noop(){}",
		"z/run.ts":   "import {save as write} from '../lib/api'; export function run(){write()}",
	}
	hint := ImportResolution{Document: "b/stale.ts", Import: FactImport{Path: "library", Names: []string{"save"}}, Targets: []string{"lib/api.ts"}, Confidence: pkg.Exact}
	// A second direct importer would sort first without the name match.
	other := ImportResolution{Document: "a/idle.ts", Import: FactImport{Path: "library"}, Targets: []string{"lib/api.ts"}, Confidence: pkg.Exact}
	s, src := dependencySession(t, files, nil, Options{Imports: []ImportResolution{other, hint}})
	hint.Import.Names[0] = "changed"
	req := analysis.Request{Goal: analysis.Callers, Roots: []analysis.Root{analysis.SymbolRoot("lib/api.ts", strings.Index(files["lib/api.ts"], "save"))}}
	g, r, err := s.Analyze(t.Context(), req)
	if err != nil || r.Status != analysis.Complete || !slices.Equal(src.reads, []string{"lib/api.ts", "b/stale.ts", "a/idle.ts", "z/run.ts"}) {
		t.Fatalf("reads=%v status=%s error=%v", src.reads, r.Status, err)
	}
	if calls := g.RelationsTo(r.SubjectID, pkg.Calls); len(calls) != 1 || calls[0].Location.Path != "z/run.ts" || !slices.Equal(r.Documents, []string{"lib/api.ts", "z/run.ts"}) {
		t.Fatalf("calls=%v documents=%v", calls, r.Documents)
	}
}

// +case=Read ahead only through the first text hit. Unparsed misses stay
// unindexed even when their bytes have already counted against the budget.
// +link=component://docs/scheduler.md#反向查找调用者
func TestCallerSearchWindow(t *testing.T) {
	files := map[string]string{
		"a.ts": "import {other} from './z'; export function first(){other()}",
		"b.ts": "import {other} from './z'; export function second(){other()}",
		"c.ts": "import {save} from './z'; export function run(){save()}",
		"d.ts": "export function later(){}",
		"z.ts": "export function save(){} export {save as other}",
	}
	req := analysis.Request{Goal: analysis.Callers, Roots: []analysis.Root{analysis.SymbolRoot("z.ts", strings.Index(files["z.ts"], "save"))}}
	s, src := dependencySession(t, files, nil, Options{MaxDocuments: 4})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	g, r, err := s.Stream(ctx, req, func(_ *graph.Graph, r analysis.Report) {
		if len(r.Documents) > 1 {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) || r.Status != analysis.Partial || s.references != nil || !slices.Equal(src.reads, []string{"z.ts", "a.ts", "b.ts", "c.ts"}) || !slices.Equal(r.Documents, []string{"a.ts", "c.ts", "z.ts"}) || !slices.Contains(r.Unindexed, "b.ts") || len(g.RelationsTo(r.SubjectID, pkg.Calls)) != 2 {
		t.Fatalf("reads=%v documents=%v unindexed=%v status=%v error=%v", src.reads, r.Documents, r.Unindexed, r.Status, err)
	}
	// A failed lookahead must not erase the earlier candidate, and the
	// failing path must not be read twice.
	s, src = dependencySession(t, files, nil, Options{})
	delete(src.files, "b.ts")
	_, r, err = s.Analyze(t.Context(), req)
	if !errors.Is(err, fs.ErrNotExist) || !slices.Equal(r.Documents, []string{"a.ts", "z.ts"}) || !slices.Equal(src.reads, []string{"z.ts", "a.ts", "b.ts"}) || !slices.Contains(r.Unindexed, "b.ts") || s.references != nil {
		t.Fatalf("failed window reads=%v documents=%v unindexed=%v error=%v", src.reads, r.Documents, r.Unindexed, err)
	}
}

// +case=The first caller brings more imports than the next batch can hold.
// A later scan can still find and publish a second caller on its last read.
// +link=component://docs/scheduler.md#反向查找调用者
func TestCallerDiscoveryWithPendingImports(t *testing.T) {
	files := map[string]string{
		"z.ts":  "export function save(){}",
		"a.ts":  "import {save} from './z'; import './n1'; import './n2'; import './n3'; import './n4'; import './n5'; export function first(){save()}",
		"b.ts":  "export function unrelated(){}",
		"c.ts":  "import {save} from './z'; export function second(){save()}",
		"n1.ts": "export const one=1", "n2.ts": "export const two=2",
		"n3.ts": "export const three=3", "n4.ts": "export const four=4", "n5.ts": "export const five=5",
	}
	s, src := dependencySession(t, files, nil, Options{MaxDocuments: 5})
	req := analysis.Request{Goal: analysis.Callers, Roots: []analysis.Root{analysis.SymbolRoot("z.ts", strings.Index(files["z.ts"], "save"))}}
	g, r, err := s.Analyze(t.Context(), req)
	if !errors.Is(err, ErrBuildBudget) || r.Status != analysis.Partial || len(g.RelationsTo(r.SubjectID, pkg.Calls)) != 2 ||
		!slices.Equal(src.reads, []string{"z.ts", "a.ts", "n1.ts", "b.ts", "c.ts"}) || !slices.Contains(r.Pending, "n2.ts") || s.references != nil {
		t.Fatalf("reads=%v documents=%v pending=%v calls=%v err=%v", src.reads, r.Documents, r.Pending, g.RelationsTo(r.SubjectID, pkg.Calls), err)
	}
}

// +case=The graph can point at the missing re-export behind an unresolved
// call. Use the last read for that module ahead of unrelated imports.
// +link=component://docs/scheduler.md#反向查找调用者
func TestCallerMissingImport(t *testing.T) {
	files := map[string]string{
		"z.ts": "export function save(){}",
		"a.ts": "import './b'; import './c'; import {save} from './y'; export function run(){save()}",
		"b.ts": "export const x=0", "c.ts": "export const y=1",
		"d.ts": "export function unused(){}",
		"y.ts": "export {save} from './z'",
	}
	s, src := dependencySession(t, files, nil, Options{MaxDocuments: 4})
	req := analysis.Request{Goal: analysis.Callers, Roots: []analysis.Root{analysis.SymbolRoot("z.ts", strings.Index(files["z.ts"], "save"))}}
	g, r, err := s.Analyze(t.Context(), req)
	if !errors.Is(err, ErrBuildBudget) || r.Status != analysis.Partial || len(g.RelationsTo(r.SubjectID, pkg.Calls)) != 1 || !slices.Equal(src.reads, []string{"z.ts", "a.ts", "b.ts", "y.ts"}) {
		t.Fatalf("reads=%v documents=%v pending=%v calls=%v err=%v", src.reads, r.Documents, r.Pending, g.RelationsTo(r.SubjectID, pkg.Calls), err)
	}
}

// +case=An importer scanned before its re-export is admitted later.
// When temporary storage is full, reload and recompute the same facts.
// +link=component://docs/resource.md#单文档事实的存储
func TestCallerLateAdmission(t *testing.T) {
	files := map[string]string{
		"agent.ts":  "import {send} from './app'; export function start(){send()}",
		"app.ts":    "import {persist as write} from './bridge'; export {write as send}; export function run(){write()}",
		"bridge.ts": "export {save as persist} from './lib'",
		"lib.ts":    "export function save(){}",
		"unused.ts": "export function unused(){}",
	}
	req := analysis.Request{Goal: analysis.Callers, Roots: []analysis.Root{analysis.SymbolRoot("lib.ts", strings.Index(files["lib.ts"], "save"))}}
	for _, tc := range []struct {
		name  string
		bytes int64
		want  int
	}{
		{"reuse", 1024, 1}, {"recompute", 1, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cache := extractionCache(t, len(files), tc.bytes)
			s, src := dependencySession(t, files, nil, Options{ExtractionCache: cache, Resources: ResourcePolicy{Concurrency: 1}})
			parsed := map[string]int{}
			parseObserver = func(path string) { parsed[path]++ }
			defer func() { parseObserver = nil }()
			g, r, err := s.Analyze(t.Context(), req)
			if err != nil || r.Status != analysis.Complete || len(g.RelationsTo(r.SubjectID, pkg.Calls)) != 2 || !slices.Contains(r.Documents, "agent.ts") || slices.Contains(r.Documents, "unused.ts") {
				t.Fatalf("documents=%v status=%v err=%v", r.Documents, r.Status, err)
			}
			reads := 0
			for _, p := range src.reads {
				if p == "agent.ts" {
					reads++
				}
			}
			if reads != tc.want || parsed["agent.ts"] != tc.want {
				t.Fatalf("reads=%v parsed=%v", src.reads, parsed)
			}
			if _, ok := cache.get(src.files["unused.ts"].Key()); ok {
				t.Fatal("scan-only file entered shared cache")
			}
			if _, ok := cache.get(src.files["agent.ts"].Key()); ok != (tc.want == 1) {
				t.Fatal("unexpected cache admission")
			}
		})
	}
}

// +case=Cancellation discards scan-only facts and partial reference coverage
// even when the first caller has already been published.
// +link=component://docs/resource.md#单文档事实的存储
func TestCallerScanReleaseOnCancel(t *testing.T) {
	files := map[string]string{
		"a.ts": "export function idle(){}",
		"b.ts": "import {save} from './z'; export function run(){save()}",
		"c.ts": "export function other(){}",
		"z.ts": "export function save(){}",
	}
	s, _ := dependencySession(t, files, nil, Options{})
	b, err := s.config.newBatch()
	if err != nil {
		t.Fatal(err)
	}
	req := analysis.Request{Goal: analysis.Callers, Roots: []analysis.Root{analysis.SymbolRoot("z.ts", strings.Index(files["z.ts"], "save"))}}
	e, err := s.newEvaluator(t.Context(), req, b)
	if err != nil {
		t.Fatal(err)
	}
	scan := b.sources.Scan
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	g, r, err := e.run(ctx, func(_ *graph.Graph, r analysis.Report) {
		if len(r.Documents) > 1 {
			if scan.Facts("a.ts") == nil || scan.Facts("b.ts") != nil {
				t.Fatal("unexpected temporary ownership")
			}
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) || scan.Len() != 0 || s.references != nil || len(g.RelationsTo(r.SubjectID, pkg.Calls)) != 1 {
		t.Fatalf("remaining=%d status=%v err=%v", scan.Len(), r.Status, err)
	}
}

// +case=Replaying a complete index for another export must change both
// the selected documents and the callers, including callback dependencies.
// +link=component://docs/scheduler.md#反向查找调用者
func TestCallerDemandPerSubject(t *testing.T) {
	files := map[string]string{
		"lib.ts":      "export function save() {} export function load() {}",
		"api.ts":      "export {save as write, load as read} from './lib'",
		"run.ts":      "import {write} from './api'; export function run(){write()}",
		"app.ts":      "import {read} from './api'; import {invoke} from './callback'; export function main(){invoke(read)}",
		"callback.ts": "export function invoke(fn:()=>void){fn()}",
	}
	s, _ := dependencySession(t, files, nil, Options{})
	all, _, err := s.Analyze(t.Context(), analysis.Request{Goal: analysis.All})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"save", "load", "save"} {
		req := analysis.Request{Goal: analysis.Callers, Roots: []analysis.Root{analysis.SymbolRoot("lib.ts", strings.Index(files["lib.ts"], name))}}
		g, r, err := s.Analyze(t.Context(), req)
		if err != nil || r.Status != analysis.Complete {
			t.Fatalf("%s: %v, %v", name, r.Status, err)
		}
		want := all.RelationsTo(r.SubjectID, pkg.Calls)
		if len(want) != 1 || !reflect.DeepEqual(g.RelationsTo(r.SubjectID, pkg.Calls), want) || slices.Contains(r.Documents, "callback.ts") != (name == "load") {
			t.Fatalf("%s: documents=%v calls=%v want=%v", name, r.Documents, g.RelationsTo(r.SubjectID, pkg.Calls), want)
		}
	}
}

// +case=A malformed candidate remains visible on cold and warm scans without hiding a valid caller.
// +link=component://docs/analysis.md#按声明查找调用者
func TestCallGoalParseDiagnostics(t *testing.T) {
	files := map[string]string{"api.py": "def save(): pass\n", "bad.py": "def :\n", "use.py": "from api import save\ndef run(): save()\n"}
	s, _ := dependencySession(t, files, nil, Options{})
	defer s.Release()
	req := analysis.Request{Goal: analysis.Callers, Roots: []analysis.Root{analysis.SymbolRoot("api.py", 4)}}
	for i := range 2 {
		g, r, err := s.Analyze(t.Context(), req)
		if err != nil || r.Status != analysis.Complete || len(g.RelationsTo(r.SubjectID, pkg.Calls)) != 1 || r.Materials.Failed != 1 || !hasDiagnostic(r.GraphReport, "parse_error") || s.references == nil {
			t.Fatalf("scan %d: status=%s docs=%v diagnostics=%v err=%v", i, r.Status, r.Documents, r.Diagnostics, err)
		}
		if c := r.Coverage(); c.Status != analysis.Complete || c.Diagnostics == 0 || c.Unindexed != 0 {
			t.Fatalf("parse failure hidden by completed scan: %+v", c)
		}
		if rows := query(t, g, `MATCH (f:Document {path:'bad.py'}) RETURN f`, nil); len(rows) != 1 {
			t.Fatalf("failed document: %v", rows)
		}
	}
	for _, goal := range []analysis.Goal{analysis.Callers, analysis.Callees} {
		req.Goal = goal
		req.Roots = []analysis.Root{analysis.SymbolRoot("bad.py", 4)}
		g, r, err := s.Analyze(t.Context(), req)
		if err == nil || g != nil || r.Status != analysis.Failed || len(r.Diagnostics) != 1 || r.Diagnostics[0].Code != "parse_error" || r.Diagnostics[0].Location.Path != "bad.py" {
			t.Fatalf("goal %v: status=%s diagnostics=%v err=%v", goal, r.Status, r.Diagnostics, err)
		}
	}
}

// +case=Scanning a candidate for callers does not admit it for binding.
// A reused reverse index must respect the new target and its scope.
// +link=component://docs/analysis.md#分析备注
func TestCallersDeferredImport(t *testing.T) {
	files := map[string]string{
		"lib.ts":   "export function save() {}",
		"audit.ts": "export function audit() {}",
		"use.ts": `import { save } from "./lib"
import { audit } from "./audit"
export function run() { save(); audit() }`,
	}
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		t.Run(string(level), func(t *testing.T) {
			s, src := dependencySession(t, files, nil, Options{Level: level})
			for i, tc := range []struct {
				target, name, deferred string
				readAudit              bool
			}{
				{"lib.ts", "save", "./audit", true},
				{"audit.ts", "audit", "./lib", true},
				{"lib.ts", "save", "./audit", false},
				{"lib.ts", "save", "", false},
			} {
				root := analysis.SymbolRoot(tc.target, strings.Index(files[tc.target], tc.name))
				req := analysis.Request{Goal: analysis.Callers, Roots: []analysis.Root{root}}
				if tc.deferred == "" {
					req.Scope.Documents = []string{"lib.ts", "use.ts"}
				}
				src.reads = nil
				g, r, err := s.Analyze(t.Context(), req)
				if err != nil || r.Status != analysis.Complete || !slices.Equal(r.Documents, []string{tc.target, "use.ts"}) {
					t.Fatalf("query %d: docs=%v status=%v err=%v", i, r.Documents, r.Status, err)
				}
				if slices.Contains(src.reads, "audit.ts") != tc.readAudit {
					t.Fatalf("query %d: reads=%v", i, src.reads)
				}
				calls := g.RelationsTo(r.SubjectID, pkg.Calls)
				if len(calls) != 1 || len(r.Gaps()) != 3 || len(r.Remarks.Missed) != 0 {
					t.Fatalf("query %d: calls=%d gaps=%+v", i, len(calls), r.Gaps())
				}
				records := r.Remarks.Analysis
				if tc.deferred == "" {
					records = r.Diagnostics
				}
				var codes []string
				for _, d := range records {
					if d.DeferredImport != tc.deferred || d.Code == "unresolved_call" && d.OwnerID != calls[0].Source {
						t.Fatalf("query %d: %+v", i, d)
					}
					codes = append(codes, d.Code)
				}
				slices.Sort(codes)
				if !slices.Equal(codes, []string{"unresolved_call", "unresolved_import", "unresolved_import_binding"}) {
					t.Fatalf("query %d: codes=%v gaps=%+v", i, codes, r.Gaps())
				}
			}
		})
	}
}

// +case=An importer admitted before its callback source is resolved must reopen on
// both a cold scan and a cached search. Only its dependency branch widens.
// +link=component://docs/scheduler.md#按导出名追踪
func TestCallerCallbackDemand(t *testing.T) {
	t.Run("alias", func(t *testing.T) {
		checkCallbackDemand(t, "export {save as write} from './lib'", "invoke(write)")
	})
	t.Run("returned", func(t *testing.T) {
		checkCallbackDemand(t, "import {save} from './lib'; export function write(){return save}", "const fn=write(); invoke(fn)")
	})
}

func checkCallbackDemand(t *testing.T, bridge, body string) {
	t.Helper()
	files := map[string]string{
		"lib.ts":    "export function save() {}",
		"app.ts":    "import {write} from './bridge'; import {invoke} from './api'; export function run(){" + body + "}",
		"bridge.ts": bridge,
		"api.ts":    "export {invoke} from './helper'",
		"helper.ts": "export function invoke(fn:()=>void){fn()}",
		"direct.ts": "import {save} from './lib'; import {audit} from './audit'; export function send(){save(); audit()}",
		"audit.ts":  "export function audit(){}",
	}
	s, src := dependencySession(t, files, nil, Options{})
	all, _, err := s.Analyze(t.Context(), analysis.Request{Goal: analysis.All})
	if err != nil {
		t.Fatal(err)
	}
	req := analysis.Request{Goal: analysis.Callers, InitialBatchSize: 2, Roots: []analysis.Root{
		analysis.SymbolRoot("lib.ts", strings.Index(files["lib.ts"], "save")), analysis.DocumentRoot("app.ts"),
	}}
	want := []string{"api.ts", "app.ts", "bridge.ts", "direct.ts", "helper.ts", "lib.ts"}
	for _, warm := range []bool{false, true} {
		src.reads = nil
		var first *graph.Graph
		var trace strings.Builder
		ctx := WithCompilerDebug(t.Context(), CompilerDebug{Trace: &trace})
		g, r, err := s.Stream(ctx, req, func(g *graph.Graph, r analysis.Report) {
			if first == nil {
				first = g
			}
		})
		if err != nil || r.Status != analysis.Complete || !slices.Equal(r.Documents, want) {
			t.Fatalf("warm=%t docs=%v status=%s err=%v", warm, r.Documents, r.Status, err)
		}
		if !slices.Equal(first.Report().Documents, []string{"app.ts", "lib.ts"}) || slices.Contains(src.reads, "audit.ts") == warm {
			t.Fatalf("warm=%t first=%v reads=%v", warm, first.Report().Documents, src.reads)
		}
		if !strings.Contains(trace.String(), `path="app.ts" import="./api" demand=DependencyClosure`) ||
			!strings.Contains(trace.String(), `path="direct.ts" import="./audit" demand=NoDemand`) {
			t.Fatalf("warm=%t unexpected import decisions:\n%s", warm, trace.String())
		}
		calls := all.RelationsTo(r.SubjectID, pkg.Calls)
		if len(calls) != 2 || !reflect.DeepEqual(g.RelationsTo(r.SubjectID, pkg.Calls), calls) {
			t.Fatalf("warm=%t calls=%v want=%v", warm, g.RelationsTo(r.SubjectID, pkg.Calls), calls)
		}
	}
}
