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

// +spec=Each goal starts cold. Compare actual reads and incoming or outgoing call
// evidence with the same declaration in the complete case graph.
// +link=component://docs/verifier/cases.md#断言范围
func checkCallGoals(ctx context.Context, t *testing.T, spec Case, docs []cg.Document, full *cg.Graph) {
	check := func(subject string, reads, documents []string, incoming bool) {
		t.Run(subject, func(t *testing.T) {
			n := symbol(t, full, subject)
			if n.NameLocation == nil || len(reads) == 0 {
				t.Fatal("expected a declaration name and explicit reads")
			}
			source := &caseSource{docs: make(map[string]cg.Document)}
			snap := analysis.Snapshot{ID: spec.ID}
			for _, doc := range docs {
				snap.Documents = append(snap.Documents, doc.Path)
				source.docs[doc.Path] = doc
			}
			s, err := cg.NewSession(snap, source, cg.Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Release()
			goal, edges := analysis.Callees, (*cg.Graph).RelationsFrom
			if incoming {
				goal, edges = analysis.Callers, (*cg.Graph).RelationsTo
			}
			root := analysis.SymbolRoot(n.NameLocation.Path, n.NameLocation.StartByte)
			g, r, err := s.Analyze(ctx, analysis.Request{Goal: goal, Roots: []analysis.Root{root}})
			if err != nil || r.Status != analysis.Complete || r.SubjectID != n.ID {
				t.Fatalf("status=%s subject=%s want=%s err=%v", r.Status, r.SubjectID, n.ID, err)
			}
			if !slices.Equal(source.reads, reads) {
				t.Errorf("read %v, want %v", source.reads, reads)
			}
			if incoming && !slices.Equal(r.Documents, documents) {
				t.Errorf("compiled %v, want %v", r.Documents, documents)
			}
			got, expected := edges(g, r.SubjectID, cg.Calls), edges(full, n.ID, cg.Calls)
			if !reflect.DeepEqual(got, expected) {
				t.Errorf("calls=%+v, full=%+v", got, expected)
			}
		})
	}
	for _, want := range spec.Callees {
		check(want.Source, want.Reads, nil, false)
	}
	for _, want := range spec.Callers {
		check(want.Target, want.Reads, want.Documents, true)
	}
}
