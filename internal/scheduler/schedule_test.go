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
	all := New(analysis.Request{Goal: analysis.AllDocuments}, nil, nil, 4)
	if all.Next() != Compile || len(all.Wave()) != 0 {
		t.Fatal("missing empty publication")
	}
	all.Commit(nil)
	if all.Next() != Complete {
		t.Fatal("empty scope did not finish")
	}

	s := New(analysis.Request{Goal: analysis.Callers, Roots: []analysis.Root{analysis.SymbolRoot("api.ts", 0)}}, []string{"api.ts"}, func(string) bool { return true }, 2)
	if s.Next() != Compile || !slices.Equal(s.Wave(), []string{"api.ts"}) {
		t.Fatal("missing declaration")
	}
	s.Commit(nil)
	if s.Next() != Scan || len(s.Pending()) != 0 {
		t.Fatal("empty queue lost reverse search")
	}
	s.Propose(Proposal{Path: "run.ts"})
	s.Scanned(true, nil)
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
	s := New(analysis.Request{Goal: analysis.AllDocuments}, slices.Clone(paths), nil, 4)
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

// +case=A caller search yields after the first candidate, then alternates
// larger compilations with further scanning. Only the end closes coverage.
// +link=component://docs/engine.md#反向查找调用者
func TestScheduleIncrementalSearch(t *testing.T) {
	s := New(analysis.Request{Goal: analysis.Callers, Roots: []analysis.Root{analysis.SymbolRoot("lib", 0)}}, []string{"lib"}, func(string) bool { return true }, 20)
	s.Wave()
	s.Commit(nil)
	batches := [][]string{{"a"}, {"b", "c"}, {"d", "e", "f", "g"}, {"h"}}
	for i, batch := range batches {
		for _, name := range batch {
			if s.Next() != Scan {
				t.Fatalf("stopped before %s", name)
			}
			s.Propose(Proposal{Path: name, Dependent: true})
		}
		s.Scanned(i == len(batches)-1, nil)
		if s.Next() != Compile || !slices.Equal(s.Wave(), batch) {
			t.Fatalf("expected batch %v", batch)
		}
		s.Commit(nil)
	}
	if s.Next() != Complete {
		t.Fatal("search did not finish")
	}
}
