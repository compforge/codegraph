package engine

import (
	"slices"
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/backend/graph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=Only a known tail that fits in the document budget may be folded.
// The All goal can skip costly prefixes, but keeps doubling if fourfold
// growth would replay more documents, or the document limit cuts off coverage.
// +link=component://docs/resource.md#文档顺序与资源开销
func TestBatchPlan(t *testing.T) {
	for _, tc := range []struct {
		goal                  analysis.Goal
		count, initial, limit int
		batches               []int
	}{
		{analysis.All, 8, 0, 8, []int{1, 2, 5}},
		{analysis.RootsOnly, 8, 0, 8, []int{1, 2, 5}},
		{analysis.All, 9, 0, 9, []int{1, 4, 4}},
		{analysis.All, 22, 0, 22, []int{1, 4, 17}},
		{analysis.All, 32, 0, 32, []int{1, 2, 4, 8, 17}},
		{analysis.All, 42, 2, 42, []int{2, 8, 32}},
		{analysis.All, 239, 0, 239, []int{1, 4, 16, 64, 154}},
		{analysis.All, 239, 0, 20, []int{1, 2, 4, 8, 5}},
		{analysis.RootsOnly, 22, 0, 22, []int{1, 2, 4, 8, 7}},
		{analysis.Callees, 22, 0, 22, []int{1, 2, 4, 8, 7}},
		{analysis.All, 8, 7, 8, []int{7, 1}},
		{analysis.All, 8, 0, 7, []int{1, 2, 4}},
		{analysis.Dependencies, 8, 0, 8, []int{1, 2, 4, 1}},
	} {
		p := newBatchPlan(tc.goal, tc.count, tc.initial, tc.limit)
		pending := tc.count
		for i, want := range tc.batches {
			if got := min(pending, p.size); got != want {
				t.Fatalf("%+v: batch %d size=%d, want %d", tc, i, got, want)
			}
			pending -= want
			p.advance(want, pending)
		}
		if p.remaining != 0 || pending != tc.count-tc.limit {
			t.Fatalf("%+v: remaining=%d pending=%d", tc, p.remaining, pending)
		}
	}
}

// +case=The first caller yields immediately. Further scans fill a growing
// batch. A temporarily empty queue cannot complete an unfinished search.
// +link=component://docs/scheduler.md#反向查找调用者
func TestCallerPublicationBatches(t *testing.T) {
	files := map[string]string{"api.ts": "export function save(){}"}
	for _, path := range []string{"b.ts", "c.ts", "d.ts", "e.ts", "f.ts", "g.ts", "h.ts", "i.ts"} {
		files[path] = "import {save} from './api'; export function run(){save()}"
	}
	s, _ := dependencySession(t, files, nil, Options{MaxDocuments: len(files)})
	req := analysis.Request{Goal: analysis.Callers, Roots: []analysis.Root{analysis.SymbolRoot("api.ts", strings.Index(files["api.ts"], "save"))}}
	var prefixes []int
	_, report, err := s.Stream(t.Context(), req, func(_ *graph.Graph, r analysis.Report) {
		prefixes = append(prefixes, len(r.Documents))
		if len(r.Unindexed) > 0 && r.Status != analysis.Partial {
			t.Fatalf("unfinished scan with status %s", r.Status)
		}
	})
	if err != nil || report.Status != analysis.Complete || !slices.Equal(prefixes, []int{1, 2, 4, 8, 9}) {
		t.Fatalf("prefixes=%v status=%s err=%v", prefixes, report.Status, err)
	}
}
