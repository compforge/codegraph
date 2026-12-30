package scheduler

import (
	"slices"
	"testing"

	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=Publish an empty scope once. A reverse lookup also starts by
// publishing the declaration, but cannot finish until search has closed.
// +link=component://docs/engine.md#按分析请求调度文档
func TestScheduleCoverage(t *testing.T) {
	all := New(analysis.Request{Roots: analysis.AllDocuments()}, nil, nil, 4)
	if all.Next() != Compile || len(all.Wave()) != 0 {
		t.Fatal("missing empty publication")
	}
	all.Commit(nil)
	if all.Next() != Complete {
		t.Fatal("empty scope did not finish")
	}

	s := New(analysis.Request{Goal: analysis.CallersAt("api.ts", 0)}, []string{"api.ts"}, func(string) bool { return true }, 2)
	if s.Next() != Compile || !slices.Equal(s.Wave(), []string{"api.ts"}) {
		t.Fatal("missing declaration")
	}
	s.Commit(nil)
	if s.Next() != Scan || len(s.Pending()) != 0 {
		t.Fatal("empty queue lost reverse search")
	}
	s.Propose(Proposal{Path: "run.ts"})
	s.FinishScan(nil)
	if s.Next() != Compile || !slices.Equal(s.Wave(), []string{"run.ts"}) {
		t.Fatal("missing caller")
	}
	s.Commit(nil)
	if s.Next() != Complete {
		t.Fatal("exact budget was not sufficient")
	}
}

// +case=Only published paths consume batch slots. The first batch doubles
// after publication and the final one stops at the remaining document limit.
// +link=component://docs/engine.md#按分析请求调度文档
func TestScheduleBudget(t *testing.T) {
	paths := []string{"a", "b", "c", "d", "e"}
	s := New(analysis.Request{Roots: analysis.AllDocuments()}, slices.Clone(paths), nil, 4)
	for _, want := range [][]string{paths[:1], paths[1:3], paths[3:4]} {
		if s.Next() != Compile || !slices.Equal(s.Wave(), want) || len(s.Wave()) != 0 {
			t.Fatalf("want %v pending %v", want, s.Pending())
		}
		s.Commit(nil)
	}
	if s.Next() != Exhausted || !slices.Equal(s.Pending(), paths[4:]) {
		t.Fatalf("lost pending %v", s.Pending())
	}
}
