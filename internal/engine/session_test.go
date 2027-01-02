package engine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"reflect"
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/backend/graph"
	"github.com/compforge/codegraph/internal/compiler/pipeline"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

type recordingSource struct {
	files map[string]Document
	reads []string
}

func (s *recordingSource) ReadDocument(ctx context.Context, path string) (Document, error) {
	s.reads = append(s.reads, path)
	d, ok := s.files[path]
	if !ok {
		return Document{}, fs.ErrNotExist
	}
	return d, ctx.Err()
}

func openSession(t *testing.T, snap analysis.Snapshot, src DocumentSource, opts Options) *Session {
	t.Helper()
	s, err := NewSession(snap, src, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Release)
	return s
}

// +case=Overlapping component selections respect deepest ownership before source reads.
// +link=component://docs/analysis.md#同一快照上的多次请求
func TestSessionScope(t *testing.T) {
	snapshot := analysis.Snapshot{ID: "v1", Documents: []string{"lib/a.go", "app/sub/c.go", "app/b.go", "other.go"}, Components: []pkg.Component{{Root: "app"}, {Root: "app/sub"}, {Root: "lib"}}}
	src := &recordingSource{files: map[string]Document{}}
	for _, path := range snapshot.Documents {
		src.files[path] = Document{Path: path, Content: []byte("package p")}
	}
	opts := Options{MaxDocuments: 2, Scope: []string{"app", "lib"}}
	s := openSession(t, snapshot, src, opts)
	snapshot.Documents[0] = "missing.go"
	snapshot.Components[0].Root = "."
	opts.Scope[0] = "."
	for _, req := range []analysis.Request{
		{},
		{Goal: analysis.All, Level: "O3"},
		{Goal: analysis.All, InitialBatchSize: -1},
		{Goal: analysis.All, Scope: analysis.Scope{Components: []string{"lib", "unknown"}}},
		{Goal: analysis.All, Scope: analysis.Scope{Documents: []string{"missing.go"}}},
		{Goal: analysis.All, Scope: analysis.Scope{Directories: []string{"unknown"}}},
		{Goal: analysis.All, Scope: analysis.Scope{Directories: []string{"lib/a.go"}}},
		{Goal: analysis.All, Scope: analysis.Scope{Directories: []string{"lib"}}, Roots: []analysis.Root{analysis.DocumentRoot("app/b.go")}},
		{Goal: analysis.All, Roots: []analysis.Root{analysis.SymbolRoot("lib/a.go", 0)}},
		{Roots: []analysis.Root{analysis.DocumentRoot("lib/a.go"), analysis.DocumentRoot("missing.go")}},
		{Roots: []analysis.Root{analysis.DocumentRoot("app/sub/c.go")}, Scope: analysis.Scope{Components: []string{"app"}}},
		{Roots: []analysis.Root{analysis.DocumentRoot("other.go")}},
		{Roots: []analysis.Root{analysis.DocumentRoot("app/b.go")}, Scope: analysis.Scope{Documents: []string{"lib/a.go"}}},
	} {
		if g, _, err := s.Analyze(t.Context(), req); err == nil || g != nil {
			t.Fatalf("accepted invalid request %+v", req)
		}
	}
	if len(src.reads) != 0 {
		t.Fatalf("premature reads %v", src.reads)
	}
	req := analysis.Request{Scope: analysis.Scope{Components: []string{"lib", "app", "app"}}, Goal: analysis.All}
	_, r, err := s.Analyze(t.Context(), req)
	want := []string{"app/b.go", "lib/a.go"}
	if err != nil || !slices.Equal(r.Documents, want) || !slices.Equal(src.reads, want) {
		t.Fatalf("documents %v reads %v err %v", r.Documents, src.reads, err)
	}
	req.Scope.Documents = []string{"app/b.go", "app/sub/c.go"}
	_, r, err = s.Analyze(t.Context(), req)
	if err != nil || !slices.Equal(r.Documents, want[:1]) {
		t.Fatalf("documents %v err %v", r.Documents, err)
	}
}

// +case=Call goals validate the effective level before reading source.
// An override on one request must not change the session default.
// +link=component://docs/analysis.md#选择分析目标
func TestSessionCallGoalLevel(t *testing.T) {
	const name = "lib.ts"
	const prefix = "export function "
	for _, goal := range []analysis.Goal{analysis.Callees, analysis.Callers} {
		s, src := dependencySession(t, map[string]string{name: prefix + "run(){}"}, nil, Options{Level: analysis.O0})
		req := analysis.Request{Goal: goal, Roots: []analysis.Root{analysis.SymbolRoot(name, len(prefix))}}
		if err := req.Validate(); err != nil {
			t.Fatalf("request before level inheritance: %v", err)
		}
		g, r, err := s.Analyze(t.Context(), req)
		if err == nil || g != nil || r.Coverage() != (analysis.Coverage{Goal: goal, Status: analysis.Failed}) || len(src.reads) != 0 {
			t.Fatalf("inherited O0: coverage=%+v reads=%v err=%v", r.Coverage(), src.reads, err)
		}
		req.Level = analysis.O1
		g, r, err = s.Analyze(t.Context(), req)
		if err != nil || r.Status != analysis.Complete || r.Analysis.Level != analysis.O1 || g.Report().Analysis.Level != analysis.O1 {
			t.Fatalf("explicit O1: status=%s level=%q err=%v", r.Status, r.Analysis.Level, err)
		}
		_, r, err = s.Analyze(t.Context(), analysis.Request{Goal: analysis.All})
		if err != nil || r.Coverage() != (analysis.Coverage{Goal: analysis.All, Status: analysis.Complete, Level: analysis.O0, Documents: 1}) {
			t.Fatalf("session coverage=%+v err=%v", r.Coverage(), err)
		}
	}
}

// +case=Raw material survives a level change, but a binding cannot survive removal of its target.
// +link=component://docs/analysis.md#同一快照上的多次请求
func TestSessionRebinds(t *testing.T) {
	a := Document{Path: "a.go", Content: []byte("package p\nfunc Run(){ Save() }")}
	b := Document{Path: "b.go", Content: []byte("package p\nfunc Save(){}")}
	src := &recordingSource{files: map[string]Document{a.Path: a, b.Path: b}}
	s := openSession(t, analysis.Snapshot{ID: "v1", Documents: []string{b.Path, a.Path}}, src, Options{Level: analysis.O0})
	local := analysis.Request{Roots: []analysis.Root{analysis.DocumentRoot(a.Path), analysis.DocumentRoot(a.Path)}}
	if _, r, err := s.Analyze(t.Context(), local); err != nil || r.Analysis.Level != analysis.O0 || !slices.Equal(src.reads, []string{a.Path}) {
		t.Fatalf("initial reads %v level %v err %v", src.reads, r.Analysis.Level, err)
	}
	full, r, err := s.Analyze(t.Context(), analysis.Request{Goal: analysis.All, Level: analysis.O2})
	if err != nil || r.Analysis.Level != analysis.O2 {
		t.Fatalf("full level %v err %v", r.Analysis.Level, err)
	}
	eager, _, err := Analyze(t.Context(), "v1", []Document{a, b}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(full.Nodes(), eager.Nodes()) || !reflect.DeepEqual(full.Relations(), eager.Relations()) {
		t.Fatal("session differs from explicit material")
	}
	local.Level = analysis.O2
	narrow, _, err := s.Analyze(t.Context(), local)
	if err != nil {
		t.Fatal(err)
	}
	s.Release()
	if g, _, err := s.Analyze(t.Context(), local); err == nil || g != nil {
		t.Fatal("accepted after release")
	}
	run := full.Find(a.Path, pkg.Function, "Run")
	if len(run) != 1 || len(full.RelationsFrom(run[0].ID, pkg.Calls)) != 1 || len(narrow.RelationsFrom(run[0].ID, pkg.Calls)) != 0 {
		t.Fatal("call must exist only in full graph")
	}
	if !slices.Equal(src.reads, []string{a.Path, b.Path}) {
		t.Fatalf("reads %v", src.reads)
	}
}

// +case=All reuses a warm root. Only an explicit cache retains the cold
// document for another request. Re-reading a miss checks snapshot identity.
// +link=component://docs/analysis.md#同一快照上的多次请求
func TestSessionAllCache(t *testing.T) {
	defer func() { parseObserver = nil }()
	for _, explicit := range []bool{false, true} {
		opts := Options{Resources: ResourcePolicy{Concurrency: 1}}
		if explicit {
			opts.ExtractionCache = extractionCache(t, 2, 1024)
		}
		s, src := dependencySession(t, map[string]string{
			"a.go": "package p; func Run(){ Save() }",
			"b.go": "package p; func Save(){}",
		}, nil, opts)
		var parsed []string
		parseObserver = func(path string) { parsed = append(parsed, path) }
		root := analysis.Request{Roots: []analysis.Root{analysis.DocumentRoot("a.go")}, Level: analysis.O0}
		all := analysis.Request{Goal: analysis.All, Level: analysis.O2}
		for _, req := range []analysis.Request{root, all, all, root} {
			if _, r, err := s.Analyze(t.Context(), req); err != nil || r.Status != analysis.Complete {
				t.Fatalf("explicit=%t goal=%v: status=%v err=%v", explicit, req.Goal, r.Status, err)
			}
		}
		want := []string{"a.go", "b.go"}
		if !explicit {
			want = append(want, "b.go")
		}
		if !slices.Equal(src.reads, want) || !slices.Equal(parsed, want) {
			t.Fatalf("explicit=%t reads=%v parses=%v want=%v", explicit, src.reads, parsed, want)
		}
		if !explicit {
			src.files["b.go"] = Document{Path: "b.go", Content: []byte("package changed")}
			if _, r, err := s.Analyze(t.Context(), all); !errors.Is(err, ErrSnapshotChanged) || r.Status != analysis.Partial {
				t.Fatalf("changed document: status=%v err=%v", r.Status, err)
			}
		}
	}
}

// +case=An import discovered in the first wave keeps the workset alive.
// The final solve can consume it before emission, even with an empty cache.
// +link=component://docs/resource.md#文档顺序与资源开销
func TestSessionWorksetLifetime(t *testing.T) {
	s, _ := dependencySession(t, map[string]string{
		"app.ts": "import {run} from './lib'; run()",
		"lib.ts": "export function run() {}",
	}, nil, Options{ExtractionCache: extractionCache(t, 1, 1)})
	b, err := s.config.newBatch()
	if err != nil {
		t.Fatal(err)
	}
	req := analysis.Request{Goal: analysis.Dependencies, Roots: []analysis.Root{analysis.DocumentRoot("app.ts")}}
	e, err := s.newEvaluator(t.Context(), req, b)
	if err != nil {
		t.Fatal(err)
	}
	var stages int
	ctx := pipeline.WithStageObserver(t.Context(), func(stage string) {
		if stage != "emit index" {
			return
		}
		stages++
		if stages == 1 && (len(b.sources.Files) != 1 || e.dependencies == nil) {
			t.Fatal("lost the importer before reading its dependency")
		}
		if stages == 2 && (b.sources != nil || e.dependencies != nil || e.incremental.Modules != nil) {
			t.Fatal("retained the workset during final emission")
		}
	})
	_, report, err := e.run(ctx, nil)
	if err != nil || report.Status != analysis.Complete || len(report.Documents) != 2 || stages != 2 {
		t.Fatalf("stages=%d documents=%v status=%v err=%v", stages, report.Documents, report.Status, err)
	}
}

func TestSessionReadFailureAndSnapshotIdentity(t *testing.T) {
	src := &recordingSource{files: map[string]Document{}}
	cache, err := NewExtractionCache(1, 1)
	if err != nil {
		t.Fatal(err)
	}
	s := openSession(t, analysis.Snapshot{ID: "v1", Documents: []string{"a.go"}}, src, Options{ExtractionCache: cache, MaxSourceBytes: 16})
	req := analysis.Request{Goal: analysis.All}
	check := func(ctx context.Context, want error) {
		t.Helper()
		g, _, err := s.Analyze(ctx, req)
		if !errors.Is(err, want) || (g == nil) != (want != nil) {
			t.Fatalf("graph present %v, got %v want %v", g != nil, err, want)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	check(ctx, context.Canceled)
	if len(src.reads) > 0 {
		t.Fatal("read on cancellation")
	}
	check(t.Context(), fs.ErrNotExist)
	src.files["a.go"] = Document{Path: "b.go"}
	check(t.Context(), ErrSnapshotChanged)
	src.files["a.go"] = Document{Path: "a.go", Content: []byte("package p")}
	check(t.Context(), nil)
	src.files["a.go"] = Document{Path: "a.go", Content: []byte("package q")}
	check(t.Context(), ErrSnapshotChanged)
}

func TestSessionSourceBudget(t *testing.T) {
	src := &recordingSource{files: map[string]Document{}}
	for _, name := range []string{"a.go", "b.go", "c.go"} {
		src.files[name] = Document{Path: name, Content: []byte("package p")}
	}
	s := openSession(t, analysis.Snapshot{ID: "v1", Documents: []string{"c.go", "b.go", "a.go"}}, src, Options{MaxSourceBytes: 12})
	g, r, err := s.Analyze(t.Context(), analysis.Request{Goal: analysis.All})
	if g == nil || r.Status != analysis.Partial || !slices.Equal(r.Pending, []string{"b.go", "c.go"}) || !errors.Is(err, ErrBuildBudget) || !slices.Equal(src.reads, []string{"a.go", "b.go"}) {
		t.Fatalf("reads %v err %v", src.reads, err)
	}
}

// +case=Each publication covers a complete prefix. Rebinding a former gap
// must not change a graph already observed by the caller.
// +link=component://docs/analysis.md#分批发布
func TestSessionPublishesPrefixes(t *testing.T) {
	src := &recordingSource{files: map[string]Document{
		"run.go":  {Path: "run.go", Content: []byte("package demo\nfunc Run(){Save()}")},
		"save.go": {Path: "save.go", Content: []byte("package demo\nfunc Save(){}")},
		"a.py":    {Path: "a.py", Content: []byte("def work(x):\n    y = x\n    return y()\n")},
		"b.ts":    {Path: "b.ts", Content: []byte("export function f(x: number) { let y = x; return y }")},
	}}
	names := []string{"run.go", "a.py", "save.go", "b.ts"}
	var docs []Document
	for _, name := range names {
		docs = append(docs, src.files[name])
	}
	for _, level := range []analysis.Level{analysis.O0, analysis.O1, analysis.O2} {
		t.Run(string(level), func(t *testing.T) {
			src.reads = nil
			cache, err := NewExtractionCache(1, 1)
			if err != nil {
				t.Fatal(err)
			}
			s := openSession(t, analysis.Snapshot{ID: "v1", Documents: names}, src, Options{Level: level, ExtractionCache: cache, Resources: ResourcePolicy{Concurrency: 1}})
			var graphs []*graph.Graph
			var parsed []string
			parseObserver = func(path string) { parsed = append(parsed, path) }
			defer func() { parseObserver = nil }()
			req := analysis.Request{Roots: []analysis.Root{analysis.DocumentRoot("run.go"), analysis.DocumentRoot("a.py"), analysis.DocumentRoot("run.go"), analysis.DocumentRoot("save.go"), analysis.DocumentRoot("b.ts")}}
			publish := func(g *graph.Graph, r analysis.Report) {
				graphs = append(graphs, g)
				n := []int{1, 3, 4}[len(graphs)-1]
				if !slices.Equal(src.reads, names[:n]) || !slices.Equal(r.Pending, names[n:]) || r.Materials.Submitted != n || (r.Status == analysis.Complete) != (n == len(names)) {
					t.Fatalf("reads=%v pending=%v status=%v", src.reads, r.Pending, r.Status)
				}
				if len(r.Pending) > 0 {
					r.Pending[0] = "changed"
				}
				r.Documents[0] = "changed"
			}
			g, r, err := s.Stream(t.Context(), req, publish)
			parseObserver = nil
			if err != nil || len(graphs) != 3 || g != graphs[2] || r.Status != analysis.Complete || len(r.Pending) != 0 {
				t.Fatalf("publications=%d status=%v err=%v", len(graphs), r.Status, err)
			}
			slices.Sort(parsed)
			if !slices.Equal(parsed, []string{"a.py", "b.ts", "run.go", "save.go"}) {
				t.Fatalf("parsed %v", parsed)
			}
			if level == analysis.O2 {
				run := graphs[0].Find("run.go", pkg.Function, "Run")
				if len(run) != 1 || len(graphs[0].RelationsFrom(run[0].ID, pkg.Calls)) != 0 || len(g.RelationsFrom(run[0].ID, pkg.Calls)) != 1 {
					t.Fatal("bad cross-batch binding")
				}
			}
			want, report, err := Analyze(t.Context(), "v1", docs, Options{Level: level})
			if err != nil {
				t.Fatal(err)
			}

			other, _, err := s.Analyze(t.Context(), analysis.Request{Goal: analysis.All, InitialBatchSize: 2})
			if err != nil {
				t.Fatal(err)
			}
			for _, actual := range []*graph.Graph{g, other} {
				if !reflect.DeepEqual(actual.Nodes(), want.Nodes()) || !reflect.DeepEqual(actual.Relations(), want.Relations()) || !reflect.DeepEqual(semanticReport(actual.Report()), semanticReport(report)) {
					t.Fatal("cumulative graph differs from one-shot result")
				}
			}
		})
	}
}

// +case=Cancellation, read errors and publication limits keep the previous
// publication of this request and report every uncommitted document.
// +link=component://docs/analysis.md#分批发布
func TestSessionInterrupted(t *testing.T) {
	a := Document{Path: "a.go", Content: []byte("package p\nfunc A(){}")}
	b := Document{Path: "b.go", Content: []byte("package p\nfunc B(){ A(); A() }")}
	_, first, err := Analyze(t.Context(), "v1", []Document{a}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		opts Options
		want error
	}{
		{"cancel", Options{}, context.Canceled},
		{"collection", Options{}, context.Canceled},
		{"read", Options{}, fs.ErrNotExist},
		{"compile", Options{Resources: ResourcePolicy{Analysis: AnalysisLimits{RawUses: 1}}}, ErrBuildBudget},
		{"publish", Options{Resources: ResourcePolicy{MaxNodes: first.Nodes}}, ErrBuildBudget},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := &recordingSource{files: map[string]Document{a.Path: a, b.Path: b}}
			if tc.name == "read" {
				delete(src.files, b.Path)
			}
			s := openSession(t, analysis.Snapshot{ID: "v1", Documents: []string{a.Path, b.Path}}, src, tc.opts)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var published []*graph.Graph
			if tc.name == "collection" {
				ctx = pipeline.WithStageObserver(ctx, func(stage string) {
					if stage == "collection" && len(published) == 1 {
						cancel()
					}
				})
			}
			g, r, err := s.Stream(ctx, analysis.Request{Goal: analysis.All}, func(g *graph.Graph, _ analysis.Report) {
				published = append(published, g)
				if tc.name == "cancel" {
					cancel()
				}
			})
			if !errors.Is(err, tc.want) || len(published) != 1 || g != published[0] || r.Status != analysis.Partial || !slices.Equal(r.Pending, []string{b.Path}) || !reflect.DeepEqual(r.GraphReport, g.Report()) {
				t.Fatalf("publications=%d status=%v pending=%v err=%v", len(published), r.Status, r.Pending, err)
			}
			if tc.name == "cancel" && len(src.reads) != 1 {
				t.Fatalf("reads after cancel %v", src.reads)
			}
			if tc.name == "read" {
				g, r, err = s.Analyze(t.Context(), analysis.Request{Roots: []analysis.Root{analysis.DocumentRoot(b.Path)}})
				if g != nil || r.Status != analysis.Failed || !errors.Is(err, fs.ErrNotExist) {
					t.Fatal("leaked graph from previous request")
				}
				src.files[b.Path] = b
				g, r, err = s.Analyze(t.Context(), analysis.Request{Goal: analysis.All})
				if g == nil || r.Status != analysis.Complete || err != nil {
					t.Fatal("retry did not finish", err)
				}
			}
		})
	}
}

func TestSessionDocumentLimit(t *testing.T) {
	src := &recordingSource{files: map[string]Document{}}
	names := []string{"a.go", "b.go", "c.go", "d.go"}
	for _, path := range names {
		src.files[path] = Document{Path: path, Content: []byte("package demo")}
	}
	s := openSession(t, analysis.Snapshot{ID: "v1", Documents: names}, src, Options{MaxDocuments: 2})
	g, r, err := s.Analyze(t.Context(), analysis.Request{Goal: analysis.All})
	if !errors.Is(err, ErrBuildBudget) || g == nil || r.Status != analysis.Partial || !slices.Equal(r.Documents, names[:2]) || !slices.Equal(r.Pending, names[2:]) || !slices.Equal(src.reads, names[:2]) {
		t.Fatalf("reads=%v covered=%v pending=%v err=%v", src.reads, r.Documents, r.Pending, err)
	}
}

func TestSessionEmptyScope(t *testing.T) {
	src := &recordingSource{}
	s := openSession(t, analysis.Snapshot{ID: "v1", Components: []pkg.Component{{Root: "empty"}}}, src, Options{})
	var calls int
	g, r, err := s.Stream(t.Context(), analysis.Request{Goal: analysis.All, Scope: analysis.Scope{Components: []string{"empty"}}}, func(*graph.Graph, analysis.Report) { calls++ })
	if err != nil || g == nil || calls != 1 || r.Status != analysis.Complete || len(src.reads) > 0 || len(r.Pending) > 0 {
		t.Fatalf("empty request: calls=%d status=%s err=%v", calls, r.Status, err)
	}
}

// +case=A failed combined final batch cannot publish its successful prefix.
// +link=component://docs/analysis.md#分批发布
func TestSessionFinalBatchFailure(t *testing.T) {
	for _, tc := range []struct {
		total     int
		published []int
	}{
		{8, []int{1, 3}},
		{22, []int{1, 5}},
		{239, []int{1, 5, 21, 85}},
	} {
		names := make([]string, tc.total)
		src := &recordingSource{files: map[string]Document{}}
		for i := range names {
			p := fmt.Sprintf("%03d.ts", i)
			names[i] = p
			if i < tc.total-1 {
				src.files[p] = Document{Path: p, Content: []byte("export {}")}
			}
		}
		s := openSession(t, analysis.Snapshot{ID: "revision", Documents: names}, src, Options{})
		var published []int
		var last *graph.Graph
		g, r, err := s.Stream(t.Context(), analysis.Request{Goal: analysis.All}, func(current *graph.Graph, r analysis.Report) {
			published = append(published, r.Materials.Submitted)
			last = current
		})
		covered := tc.published[len(tc.published)-1]
		if !errors.Is(err, fs.ErrNotExist) || g == nil || g != last || r.Status != analysis.Partial ||
			!slices.Equal(published, tc.published) || !slices.Equal(r.Documents, names[:covered]) || !slices.Equal(r.Pending, names[covered:]) {
			t.Fatalf("total=%d published=%v documents=%d pending=%d err=%v", tc.total, published, len(r.Documents), len(r.Pending), err)
		}
	}
}
