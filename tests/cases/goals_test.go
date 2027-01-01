package cases

import (
	"context"
	"reflect"
	"slices"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

type caseSource struct {
	docs  map[string]cg.Document
	reads []string
}

func (s *caseSource) ReadDocument(_ context.Context, path string) (cg.Document, error) {
	s.reads = append(s.reads, path)
	return s.docs[path], nil
}

// +spec=Compare each goal with an independent analysis at the same level.
// +link=component://docs/verifier/cases.md#分批分析的一致性
func checkGoals(ctx context.Context, t *testing.T, spec Case, docs []cg.Document, full *cg.Graph) {
	if len(spec.Callers)+len(spec.Callees) == 0 && spec.Prefix == nil {
		return
	}
	snap := analysis.Snapshot{ID: spec.ID}
	files := make(map[string]cg.Document)
	for _, doc := range docs {
		snap.Documents = append(snap.Documents, doc.Path)
		files[doc.Path] = doc
	}
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		t.Run(string(level), func(t *testing.T) {
			baseline := full
			if level != full.Report().Analysis.Level {
				baseline = analyze(t, ctx, snap.ID, docs, level)
			}
			c := goalCase{snapshot: snap, files: files, level: level, full: baseline}
			t.Run("All", func(t *testing.T) {
				c.checkAll(ctx, t, snap.Documents, 1)
			})
			t.Run("All-reversed", func(t *testing.T) {
				order := slices.Clone(snap.Documents)
				slices.Reverse(order)
				c.checkAll(ctx, t, order, 2)
			})
			if p := spec.Prefix; p != nil {
				t.Run("Prefix", func(t *testing.T) {
					history := c.checkAll(ctx, t, p.Documents, len(p.Documents))
					first, last := history[0], history[len(history)-1]
					if len(history) < 2 || !slices.Equal(first.Report().Documents, slices.Sorted(slices.Values(p.Documents))) {
						t.Fatalf("expected first publication with %v before completion", p.Documents)
					}
					content := contents(docs)
					checkRelations(t, first, content, p.Relations)
					checkRelations(t, last, content, spec.Relations)
				})
			}
			for _, want := range spec.Callees {
				c.checkCalls(ctx, t, analysis.Callees, want.Source, want.Reads, want.checkReport)
			}
			for _, want := range spec.Callers {
				c.checkCalls(ctx, t, analysis.Callers, want.Target, want.Reads, func(t *testing.T, r analysis.Report) {
					if !slices.Equal(r.Documents, want.Documents) {
						t.Errorf("compiled %v, want %v", r.Documents, want.Documents)
					}
				})
			}
		})
	}
}

type goalCase struct {
	snapshot analysis.Snapshot
	files    map[string]cg.Document
	level    analysis.Level
	full     *cg.Graph
}

func analyze(t *testing.T, ctx context.Context, id string, docs []cg.Document, level analysis.Level) *cg.Graph {
	t.Helper()
	g, _, err := cg.Analyze(ctx, id, docs, cg.Options{Level: level})
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func (c goalCase) checkAll(ctx context.Context, t *testing.T, order []string, size int) []*cg.Graph {
	t.Helper()
	req := analysis.Request{Goal: analysis.All, InitialBatchSize: size}
	for _, name := range order {
		req.Roots = append(req.Roots, analysis.DocumentRoot(name))
	}
	history, report, reads := c.stream(ctx, t, req, "")
	if got, want := len(history[0].Report().Documents), min(size, len(c.files)); got != want {
		t.Fatalf("first batch covered %d documents, want %d", got, want)
	}
	if !slices.Equal(report.Documents, c.snapshot.Documents) {
		t.Fatalf("compiled %v, want %v", report.Documents, c.snapshot.Documents)
	}
	if len(reads) < len(order) || !slices.Equal(reads[:len(order)], order) {
		t.Fatalf("read %v, expected to start with %v", reads, order)
	}
	return history
}

// +spec=Each publication must match a fresh solve of exactly its admitted
// documents, both now and after subsequent batches and session release.
// +link=component://docs/verifier/cases.md#分批分析的一致性
func (c goalCase) stream(ctx context.Context, t *testing.T, req analysis.Request, subjectID string) ([]*cg.Graph, analysis.Report, []string) {
	t.Helper()
	source := &caseSource{docs: c.files}
	s, err := cg.NewSession(c.snapshot, source, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Release()
	req.Level = c.level
	var history []*cg.Graph
	g, r, err := s.Stream(ctx, req, func(g *cg.Graph, r analysis.Report) {
		history = append(history, g)
		if r.Analysis.Level != c.level {
			t.Fatalf("batch %d: level=%s, want %s", len(history), r.Analysis.Level, c.level)
		}
		if r.SubjectID != subjectID {
			t.Fatalf("batch %d: subject=%q, want %q", len(history), r.SubjectID, subjectID)
		}
		if subjectID != "" {
			if _, ok := g.Node(subjectID); !ok {
				t.Fatalf("batch %d: missing subject %q", len(history), subjectID)
			}
		}
		if !reflect.DeepEqual(g.Report(), r.GraphReport) {
			t.Fatalf("batch %d: graph and coverage report disagree", len(history))
		}
		want := c.full
		if !slices.Equal(r.Documents, c.snapshot.Documents) {
			var docs []cg.Document
			for _, name := range r.Documents {
				docs = append(docs, c.files[name])
			}
			want = analyze(t, ctx, c.snapshot.ID, docs, c.level)
		}
		checkPublication(t, g, want)
		t.Cleanup(func() { checkPublication(t, g, want) })
	})
	if err != nil || r.Status != analysis.Complete || len(r.Pending)+len(r.Unindexed) != 0 {
		t.Fatalf("status=%s pending=%v unindexed=%v err=%v", r.Status, r.Pending, r.Unindexed, err)
	}
	if len(history) == 0 || g != history[len(history)-1] {
		t.Fatalf("result does not match the last of %d publications", len(history))
	}
	return history, r, source.reads
}

func checkPublication(t *testing.T, got, want *cg.Graph) {
	t.Helper()
	check := func(label string, a, b any) {
		t.Helper()
		if !reflect.DeepEqual(a, b) {
			t.Fatalf("%v: incremental and fresh %s differ\ngot %+v\nwant %+v", want.Report().Documents, label, a, b)
		}
	}
	check("nodes", got.Nodes(), want.Nodes())
	check("relations", got.Relations(), want.Relations())
	check("document dependencies", got.DocumentDependencies(), want.DocumentDependencies())
	check("directory dependencies", got.DirectoryDependencies(), want.DirectoryDependencies())
	report := func(g *cg.Graph) analysis.GraphReport {
		r := g.Report()
		// A fresh analysis sees only admitted documents. Replay just the
		// goal-specific annotations in their original diagnostic channels.
		remarks := r.Remarks.Analysis
		r.Remarks.Analysis = nil
		for _, d := range remarks {
			if d.DeferredImport == "" {
				r.Remarks.Analysis = append(r.Remarks.Analysis, d)
				continue
			}
			d.DeferredImport = ""
			r.RecordGap(d)
		}
		r.SortFindings()
		r.Analysis.Duration, r.Selection.Duration, r.Publication.Duration = 0, 0, 0
		return r
	}
	check("reports", report(got), report(want))
}
