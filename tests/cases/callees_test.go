package cases

import (
	"context"
	"reflect"
	"slices"
	"testing"

	cg "github.com/compforge/codegraph"
)

type caseSource struct {
	docs  map[string]cg.Document
	reads []string
}

func (s *caseSource) ReadDocument(_ context.Context, path string) (cg.Document, error) {
	s.reads = append(s.reads, path)
	return s.docs[path], nil
}

// +spec=Each goal starts cold. Compare actual reads and all outgoing call
// evidence with the same declaration in the complete case graph.
// +link=component://docs/verifier/cases.md#断言范围
func checkCallees(ctx context.Context, t *testing.T, spec Case, docs []cg.Document, full *cg.Graph) {
	for _, want := range spec.Callees {
		t.Run(want.Source, func(t *testing.T) {
			n := symbol(t, full, want.Source)
			if n.NameLocation == nil || len(want.Reads) == 0 {
				t.Fatal("expected a declaration name and explicit reads")
			}
			source := &caseSource{docs: make(map[string]cg.Document)}
			snap := cg.Snapshot{ID: spec.ID}
			for _, doc := range docs {
				snap.Documents = append(snap.Documents, doc.Path)
				source.docs[doc.Path] = doc
			}
			s, err := cg.NewSession(snap, source, cg.Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Release()
			goal := cg.CalleesAt(n.NameLocation.Path, n.NameLocation.StartByte)
			g, r, err := s.Analyze(ctx, cg.AnalysisRequest{Goal: goal})
			if err != nil || r.Status != cg.AnalysisComplete || r.SubjectID != n.ID {
				t.Fatalf("status=%s subject=%s want=%s err=%v", r.Status, r.SubjectID, n.ID, err)
			}
			if !slices.Equal(source.reads, want.Reads) {
				t.Errorf("read %v, want %v", source.reads, want.Reads)
			}
			got, expected := g.RelationsFrom(r.SubjectID, cg.Calls), full.RelationsFrom(n.ID, cg.Calls)
			if !reflect.DeepEqual(got, expected) {
				t.Errorf("callees=%+v, full=%+v", got, expected)
			}
		})
	}
}
