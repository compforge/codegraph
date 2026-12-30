package engine

import (
	"context"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/compforge/codegraph/internal/backend/graph"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

func hasDiagnostic(r analysis.GraphReport, code string) bool {
	return slices.ContainsFunc(r.Gaps(), func(d pkg.Diagnostic) bool { return d.Code == code })
}

// addDocumentsSync keeps existing build-contract tests focused on the final
// published batch while production callers use AddDocuments followed by Wait.
func (g *Batch) addDocumentsSync(ctx context.Context, docs ...Document) (analysis.GraphReport, error) {
	if err := g.AddDocuments(ctx, docs...); err != nil {
		return g.Report(), err
	}
	return g.Wait(ctx)
}

func fixture() fstest.MapFS {
	return fstest.MapFS{
		"main.go":       {Data: []byte("package app\nimport lib \"example.org/demo/lib\"\n// +spec=`review keeps source evidence`\n// +case:id=call,expect=`two calls`\n// +rule=`do not merge call sites`\n// +link=docs/review.md\n// +doc=`entrypoint documentation`\nfunc Entry(){ lib.Work(); lib.Work(); helper() }\n")},
		"helper.go":     {Data: []byte("package app\nfunc helper(){ helper() }\n")},
		"lib/work.go":   {Data: []byte("package worker\nfunc Work(){ End() }\nfunc End(){}\n")},
		"entry_test.go": {Data: []byte("package app\n// +case=`entry regression`\nfunc TestEntry(){ Entry() }\n")},
	}
}

func documents(source fstest.MapFS, paths ...string) []Document {
	out := make([]Document, 0, len(paths))
	for _, path := range paths {
		out = append(out, Document{Path: path, Content: source[path].Data})
	}
	return out
}

func built(t *testing.T, opts Options) *graph.Graph {
	t.Helper()
	opts.ModulePath = "example.org/demo"
	g, r, err := Analyze(context.Background(), "rev-A", documents(fixture(), "main.go", "helper.go", "lib/work.go", "entry_test.go"), opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Gaps()) != 0 {
		t.Fatalf("partial: %+v", r)
	}
	return g
}

func query(t *testing.T, g *graph.Graph, q string, params map[string]any) []map[string]any {
	t.Helper()
	rows, err := g.Query(context.Background(), q, params)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func querySession(t *testing.T, g *batchQueue, q string, params map[string]any) []map[string]any {
	t.Helper()
	rows, err := g.Result().Query(context.Background(), q, params)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

// addDocumentsSync keeps existing build-contract tests focused on the final
// published batch while production callers use AddDocuments followed by Wait.
func (g *batchQueue) addDocumentsSync(ctx context.Context, docs ...Document) (analysis.GraphReport, error) {
	if err := g.AddDocuments(ctx, docs...); err != nil {
		return g.Report(), err
	}
	return g.Wait(ctx)
}

func newTestSession(snapshot string, opts Options) (*batchQueue, error) {
	b, err := NewBatch(snapshot, opts)
	if err != nil {
		return nil, err
	}
	return newBatchQueue(b)
}

func buildTestSession(ctx context.Context, snapshot string, docs []Document, opts Options) (*batchQueue, analysis.GraphReport, error) {
	s, err := newTestSession(snapshot, opts)
	if err != nil {
		return nil, analysis.GraphReport{}, err
	}
	if err := s.AddDocuments(ctx, docs...); err != nil {
		return nil, s.Report(), err
	}
	r, err := s.Wait(ctx)
	return s, r, err
}

func buildTestBuilder(ctx context.Context, snapshot string, docs []Document, opts Options) (*Batch, analysis.GraphReport, error) {
	b, err := NewBatch(snapshot, opts)
	if err != nil {
		return nil, analysis.GraphReport{}, err
	}
	if err := b.AddDocuments(ctx, docs...); err != nil {
		return b, b.Report(), err
	}
	report, err := b.Wait(ctx)
	return b, report, err
}

func builtBuilder(t *testing.T, opts Options) *Batch {
	t.Helper()
	opts.ModulePath = "example.org/demo"
	b, _, err := buildTestBuilder(context.Background(), "rev-A", documents(fixture(), "main.go", "helper.go", "lib/work.go", "entry_test.go"), opts)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Timings describe an execution; all semantic counters and diagnostics must match.
func semanticReport(r analysis.GraphReport) analysis.GraphReport {
	r.Analysis.Duration = 0
	r.Selection.Duration = 0
	r.Publication.Duration = 0
	return r
}
