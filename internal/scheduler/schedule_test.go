package scheduler

import (
	"fmt"
	"slices"
	"testing"

	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=Publish an empty scope once. A reverse lookup also starts by
// publishing the declaration, but cannot finish until search has closed.
// +link=component://docs/scheduler.md#按分析请求调度文档
func TestScheduleCoverage(t *testing.T) {
	all := New(Input{Goal: analysis.All, MaxDocuments: 4})
	if all.Next() != Compile || len(all.Wave()) != 0 {
		t.Fatal("missing empty publication")
	}
	all.Commit(Feedback{})
	if all.Next() != Complete {
		t.Fatal("empty scope did not finish")
	}

	s := New(Input{Goal: analysis.Callers, Roots: []string{"api.ts"}, Allowed: func(string) bool { return true }, MaxDocuments: 2})
	if s.Next() != Compile || !slices.Equal(s.Wave(), []string{"api.ts"}) {
		t.Fatal("missing declaration")
	}
	s.Commit(Feedback{})
	if s.Next() != Scan || len(s.Pending()) != 0 {
		t.Fatal("empty queue lost reverse search")
	}
	s.Propose(Proposal{Path: "run.ts"})
	s.Scanned(true)
	if s.Next() != Compile || !slices.Equal(s.Wave(), []string{"run.ts"}) {
		t.Fatal("missing caller")
	}
	s.Commit(Feedback{})
	if s.Next() != Complete {
		t.Fatal("exact budget was not sufficient")
	}
}

// +case=Only published paths consume batch slots. The first batch doubles
// after publication and the final one stops at the remaining document limit.
// +link=component://docs/scheduler.md#按分析请求调度文档
func TestScheduleBudget(t *testing.T) {
	paths := []string{"a", "b", "c", "d", "e"}
	s := New(Input{Goal: analysis.All, Documents: slices.Clone(paths), MaxDocuments: 4})
	for _, want := range [][]string{paths[:1], paths[1:3], paths[3:4]} {
		if s.Next() != Compile || !slices.Equal(s.Wave(), want) || len(s.Wave()) != 0 {
			t.Fatalf("want %v pending %v", want, s.Pending())
		}
		s.Commit(Feedback{})
	}
	if s.Next() != Exhausted || !slices.Equal(s.Pending(), paths[4:]) {
		t.Fatalf("lost pending %v", s.Pending())
	}
}

// +case=A caller search yields after the first candidate, then alternates
// larger compilations with further scanning. Only the end closes coverage.
// +link=component://docs/scheduler.md#反向查找调用者
func TestScheduleIncrementalSearch(t *testing.T) {
	s := New(Input{Goal: analysis.Callers, Roots: []string{"lib"}, Allowed: func(string) bool { return true }, MaxDocuments: 20})
	s.Wave()
	s.Commit(Feedback{})
	batches := [][]string{{"a"}, {"b", "c"}, {"d", "e", "f", "g"}, {"h"}}
	for i, batch := range batches {
		for _, name := range batch {
			if s.Next() != Scan {
				t.Fatalf("stopped before %s", name)
			}
			s.Propose(Proposal{Path: name, Dependent: true})
		}
		s.Scanned(i == len(batches)-1)
		if s.Next() != Compile || !slices.Equal(s.Wave(), batch) {
			t.Fatalf("expected batch %v", batch)
		}
		if s.FinalBatch() != (i == len(batches)-1) {
			t.Fatalf("batch %v final=%t while scanning=%t", batch, s.FinalBatch(), s.NeedsIndex())
		}
		s.Commit(Feedback{})
	}
	if s.Next() != Complete {
		t.Fatal("search did not finish")
	}
}

// +case=Only a known tail that fits in the document budget may be folded.
// The All goal can skip costly prefixes, but keeps doubling if fourfold
// growth would replay more documents, or the document limit cuts off coverage.
// +link=component://docs/resource.md#文档顺序与资源开销
func TestScheduleFinalBatch(t *testing.T) {
	paths := make([]string, 239)
	for i := range paths {
		paths[i] = fmt.Sprintf("%03d", i)
	}
	for _, tc := range []struct {
		goal                  analysis.Goal
		count, initial, limit int
		batches               []int
		end                   Action
	}{
		{analysis.All, 8, 0, 8, []int{1, 2, 5}, Complete},
		{analysis.RootsOnly, 8, 0, 8, []int{1, 2, 5}, Complete},
		{analysis.All, 9, 0, 9, []int{1, 4, 4}, Complete},
		{analysis.All, 22, 0, 22, []int{1, 4, 17}, Complete},
		{analysis.All, 32, 0, 32, []int{1, 2, 4, 8, 17}, Complete},
		{analysis.All, 42, 2, 42, []int{2, 8, 32}, Complete},
		{analysis.All, 239, 0, 239, []int{1, 4, 16, 64, 154}, Complete},
		{analysis.All, 239, 0, 20, []int{1, 2, 4, 8, 5}, Exhausted},
		{analysis.RootsOnly, 22, 0, 22, []int{1, 2, 4, 8, 7}, Complete},
		{analysis.Callees, 22, 0, 22, []int{1, 2, 4, 8, 7}, Complete},
		{analysis.All, 8, 7, 8, []int{7, 1}, Complete},
		{analysis.All, 8, 0, 7, []int{1, 2, 4}, Exhausted},
		{analysis.Dependencies, 8, 0, 8, []int{1, 2, 4, 1}, Complete},
	} {
		input := Input{Goal: tc.goal, InitialBatchSize: tc.initial, MaxDocuments: tc.limit}
		if tc.goal == analysis.All {
			input.Documents = slices.Clone(paths[:tc.count])
		} else {
			input.Roots = slices.Clone(paths[:tc.count])
		}
		s := New(input)
		offset := 0
		for i, n := range tc.batches {
			if s.Next() != Compile || !slices.Equal(s.Wave(), paths[offset:offset+n]) || len(s.Wave()) != 0 {
				t.Fatalf("%+v: expected batch of %d, pending=%v", tc, n, s.Pending())
			}
			if s.FinalBatch() != (i == len(tc.batches)-1) {
				t.Fatalf("%+v: batch %d final=%t", tc, i, s.FinalBatch())
			}
			offset += n
			s.Commit(Feedback{})
		}
		if s.Next() != tc.end || !slices.Equal(s.Pending(), paths[tc.limit:tc.count]) {
			t.Fatalf("%+v: end=%v pending=%v", tc, s.Next(), s.Pending())
		}
	}
}

// +case=Compiler feedback survives reverse discovery even when a lone
// candidate needed no sorting at commit. Rediscovery cannot erase its vote.
// +link=component://docs/scheduler.md#根据导入事实调度
func TestScanUsesCommittedImportSites(t *testing.T) {
	s := New(Input{Goal: analysis.Callers, Roots: []string{"entry"}, Allowed: func(string) bool { return true }, MaxDocuments: 8})
	s.Wave()
	z := Proposal{Path: "z", Import: Site{Path: "entry", Start: 7}}
	s.Propose(z)
	s.Commit(Feedback{MissingModules: func(yield func(string, int) bool) {
		yield(z.Import.Path, z.Import.Start)
	}})
	s.Propose(z)
	s.Propose(Proposal{Path: "a", Dependent: true, Local: true})
	s.Scanned(false)
	if got := s.Pending(); !slices.Equal(got, []string{"z", "a"}) {
		t.Fatalf("rank after scan = %v", got)
	}
}
