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
	if _, _, err := s.Analyze(t.Context(), AnalysisRequest{Roots: AllDocuments()}); !errors.Is(err, ErrBuildBudget) {
		t.Fatal(err)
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
	g, _, err := s.Analyze(t.Context(), AnalysisRequest{Roots: AllDocuments()})
	if g != nil || !errors.Is(err, ErrBuildBudget) || !slices.Equal(src.reads, []string{"a.go", "b.go"}) {
		t.Fatalf("reads %v err %v", src.reads, err)
	}
}
