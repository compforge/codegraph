package codegraph

import (
	"context"
	"errors"
	"io/fs"
	"reflect"
	"slices"
	"testing"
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

func openSession(t *testing.T, snap Snapshot, src DocumentSource, opts Options) *Session {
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
	snapshot := Snapshot{ID: "v1", Documents: []string{"lib/a.go", "app/sub/c.go", "app/b.go", "other.go"}, Components: []Component{{Root: "app"}, {Root: "app/sub"}, {Root: "lib"}}}
	src := &recordingSource{files: map[string]Document{}}
	for _, path := range snapshot.Documents {
		src.files[path] = Document{Path: path, Content: []byte("package p")}
	}
	opts := Options{MaxDocuments: 2, Scope: []string{"app", "lib"}}
	s := openSession(t, snapshot, src, opts)
	snapshot.Documents[0] = "missing.go"
	snapshot.Components[0].Root = "."
	opts.Scope[0] = "."
	for _, req := range []AnalysisRequest{
		{},
		{Roots: AllDocuments(), Level: "O3"},
		{Roots: AllDocuments(), InitialBatchSize: -1},
		{Roots: AllDocuments(), Scope: SearchScope{Components: []string{"lib", "unknown"}}},
		{Roots: AllDocuments(), Scope: SearchScope{Documents: []string{"missing.go"}}},
		{Roots: append(AllDocuments(), DocumentRoot("lib/a.go"))},
		{Roots: []Root{DocumentRoot("lib/a.go"), DocumentRoot("missing.go")}},
		{Roots: []Root{DocumentRoot("app/sub/c.go")}, Scope: SearchScope{Components: []string{"app"}}},
		{Roots: []Root{DocumentRoot("other.go")}},
		{Roots: []Root{DocumentRoot("app/b.go")}, Scope: SearchScope{Documents: []string{"lib/a.go"}}},
	} {
		if g, _, err := s.Analyze(t.Context(), req); err == nil || g != nil {
			t.Fatalf("accepted invalid request %+v", req)
		}
	}
	if len(src.reads) != 0 {
		t.Fatalf("premature reads %v", src.reads)
	}
	req := AnalysisRequest{Scope: SearchScope{Components: []string{"lib", "app", "app"}}, Roots: AllDocuments()}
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

// +case=Raw material survives a level change, but a binding cannot survive removal of its target.
// +link=component://docs/analysis.md#同一快照上的多次请求
func TestSessionRebinds(t *testing.T) {
	a := Document{Path: "a.go", Content: []byte("package p\nfunc Run(){ Save() }")}
	b := Document{Path: "b.go", Content: []byte("package p\nfunc Save(){}")}
	src := &recordingSource{files: map[string]Document{a.Path: a, b.Path: b}}
	s := openSession(t, Snapshot{ID: "v1", Documents: []string{b.Path, a.Path}}, src, Options{Level: O0})
	local := AnalysisRequest{Roots: []Root{DocumentRoot(a.Path), DocumentRoot(a.Path)}}
	if _, r, err := s.Analyze(t.Context(), local); err != nil || r.Analysis.Level != O0 || !slices.Equal(src.reads, []string{a.Path}) {
		t.Fatalf("initial reads %v level %v err %v", src.reads, r.Analysis.Level, err)
	}
	full, r, err := s.Analyze(t.Context(), AnalysisRequest{Roots: AllDocuments(), Level: O2})
	if err != nil || r.Analysis.Level != O2 {
		t.Fatalf("full level %v err %v", r.Analysis.Level, err)
	}
	eager, _, err := Analyze(t.Context(), "v1", []Document{a, b}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(full.Nodes(), eager.Nodes()) || !reflect.DeepEqual(full.Relations(), eager.Relations()) {
		t.Fatal("session differs from explicit material")
	}
	local.Level = O2
	narrow, _, err := s.Analyze(t.Context(), local)
	if err != nil {
		t.Fatal(err)
	}
	s.Release()
	if g, _, err := s.Analyze(t.Context(), local); err == nil || g != nil {
		t.Fatal("accepted after release")
	}
	run := full.Find(a.Path, Function, "Run")
	if len(run) != 1 || len(full.RelationsFrom(run[0].ID, Calls)) != 1 || len(narrow.RelationsFrom(run[0].ID, Calls)) != 0 {
		t.Fatal("call must exist only in full graph")
	}
	if !slices.Equal(src.reads, []string{a.Path, b.Path}) {
		t.Fatalf("reads %v", src.reads)
	}
}

func TestSessionReadFailureAndSnapshotIdentity(t *testing.T) {
	src := &recordingSource{files: map[string]Document{}}
	cache, err := NewExtractionCache(1, 1)
	if err != nil {
		t.Fatal(err)
	}
	s := openSession(t, Snapshot{ID: "v1", Documents: []string{"a.go"}}, src, Options{ExtractionCache: cache, MaxSourceBytes: 16})
	req := AnalysisRequest{Roots: AllDocuments()}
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
	s := openSession(t, Snapshot{ID: "v1", Documents: []string{"c.go", "b.go", "a.go"}}, src, Options{MaxSourceBytes: 12})
	g, r, err := s.Analyze(t.Context(), AnalysisRequest{Roots: AllDocuments()})
	if g == nil || r.Status != AnalysisPartial || !slices.Equal(r.Pending, []string{"b.go", "c.go"}) || !errors.Is(err, ErrBuildBudget) || !slices.Equal(src.reads, []string{"a.go", "b.go"}) {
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
	for _, level := range []AnalysisLevel{O0, O1, O2} {
		t.Run(string(level), func(t *testing.T) {
			src.reads = nil
			cache, err := NewExtractionCache(1, 1)
			if err != nil {
				t.Fatal(err)
			}
			s := openSession(t, Snapshot{ID: "v1", Documents: names}, src, Options{Level: level, ExtractionCache: cache, Resources: ResourcePolicy{Concurrency: 1}})
			var graphs []*Graph
			var parsed []string
			parseObserver = func(path string) { parsed = append(parsed, path) }
			defer func() { parseObserver = nil }()
			req := AnalysisRequest{Roots: []Root{DocumentRoot("run.go"), DocumentRoot("a.py"), DocumentRoot("run.go"), DocumentRoot("save.go"), DocumentRoot("b.ts")}}
			req.OnPublish = func(g *Graph, r SessionReport) {
				graphs = append(graphs, g)
				n := []int{1, 3, 4}[len(graphs)-1]
				if !slices.Equal(src.reads, names[:n]) || !slices.Equal(r.Pending, names[n:]) || r.Materials.Submitted != n || (r.Status == AnalysisComplete) != (n == len(names)) {
					t.Fatalf("reads=%v pending=%v status=%v", src.reads, r.Pending, r.Status)
				}
				if len(r.Pending) > 0 {
					r.Pending[0] = "changed"
				}
				r.Documents[0] = "changed"
			}
			g, r, err := s.Analyze(t.Context(), req)
			parseObserver = nil
			if err != nil || len(graphs) != 3 || g != graphs[2] || r.Status != AnalysisComplete || len(r.Pending) != 0 {
				t.Fatalf("publications=%d status=%v err=%v", len(graphs), r.Status, err)
			}
			slices.Sort(parsed)
			if !slices.Equal(parsed, []string{"a.py", "b.ts", "run.go", "save.go"}) {
				t.Fatalf("parsed %v", parsed)
			}
			if level == O2 {
				run := graphs[0].Find("run.go", Function, "Run")
				if len(run) != 1 || len(graphs[0].RelationsFrom(run[0].ID, Calls)) != 0 || len(g.RelationsFrom(run[0].ID, Calls)) != 1 {
					t.Fatal("bad cross-batch binding")
				}
			}
			want, report, err := Analyze(t.Context(), "v1", docs, Options{Level: level})
			if err != nil {
				t.Fatal(err)
			}

			other, _, err := s.Analyze(t.Context(), AnalysisRequest{Roots: AllDocuments(), InitialBatchSize: 2})
			if err != nil {
				t.Fatal(err)
			}
			for _, actual := range []*Graph{g, other} {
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
		{"read", Options{}, fs.ErrNotExist},
		{"compile", Options{Resources: ResourcePolicy{Analysis: AnalysisLimits{RawUses: 1}}}, ErrBuildBudget},
		{"publish", Options{Resources: ResourcePolicy{MaxNodes: first.Nodes}}, ErrBuildBudget},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := &recordingSource{files: map[string]Document{a.Path: a, b.Path: b}}
			if tc.name == "read" {
				delete(src.files, b.Path)
			}
			s := openSession(t, Snapshot{ID: "v1", Documents: []string{a.Path, b.Path}}, src, tc.opts)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var published []*Graph
			g, r, err := s.Analyze(ctx, AnalysisRequest{Roots: AllDocuments(), OnPublish: func(g *Graph, _ SessionReport) {
				published = append(published, g)
				if tc.name == "cancel" {
					cancel()
				}
			}})
			if !errors.Is(err, tc.want) || len(published) != 1 || g != published[0] || r.Status != AnalysisPartial || !slices.Equal(r.Pending, []string{b.Path}) || !reflect.DeepEqual(r.AnalysisReport, g.Report()) {
				t.Fatalf("publications=%d status=%v pending=%v err=%v", len(published), r.Status, r.Pending, err)
			}
			if tc.name == "cancel" && len(src.reads) != 1 {
				t.Fatalf("reads after cancel %v", src.reads)
			}
			if tc.name == "read" {
				g, r, err = s.Analyze(t.Context(), AnalysisRequest{Roots: []Root{DocumentRoot(b.Path)}})
				if g != nil || r.Status != AnalysisFailed || !errors.Is(err, fs.ErrNotExist) {
					t.Fatal("leaked graph from previous request")
				}
				src.files[b.Path] = b
				g, r, err = s.Analyze(t.Context(), AnalysisRequest{Roots: AllDocuments()})
				if g == nil || r.Status != AnalysisComplete || err != nil {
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
	s := openSession(t, Snapshot{ID: "v1", Documents: names}, src, Options{MaxDocuments: 2})
	g, r, err := s.Analyze(t.Context(), AnalysisRequest{Roots: AllDocuments()})
	if !errors.Is(err, ErrBuildBudget) || g == nil || r.Status != AnalysisPartial || !slices.Equal(r.Documents, names[:2]) || !slices.Equal(r.Pending, names[2:]) || !slices.Equal(src.reads, names[:2]) {
		t.Fatalf("reads=%v covered=%v pending=%v err=%v", src.reads, r.Documents, r.Pending, err)
	}
}

func TestSessionEmptyScope(t *testing.T) {
	src := &recordingSource{}
	s := openSession(t, Snapshot{ID: "v1", Components: []Component{{Root: "empty"}}}, src, Options{})
	var calls int
	g, r, err := s.Analyze(t.Context(), AnalysisRequest{Roots: AllDocuments(), Scope: SearchScope{Components: []string{"empty"}}, OnPublish: func(*Graph, SessionReport) { calls++ }})
	if err != nil || g == nil || calls != 1 || r.Status != AnalysisComplete || len(src.reads) > 0 || len(r.Pending) > 0 {
		t.Fatalf("empty request: calls=%d status=%s err=%v", calls, r.Status, err)
	}
}
