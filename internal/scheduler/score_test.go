package scheduler

import (
	"slices"
	"testing"
)

// +case=Revisiting an import cannot inflate its score. Compiler feedback
// applies only to the matching site and expires on the next publication.
// +link=component://docs/engine.md#根据导入事实调度
func TestRankByCurrentEvidence(t *testing.T) {
	q := newQueue([]string{"entry", "other"}, func(string) bool { return true })
	q.reserve(1)
	a := Proposal{Path: "a", Import: Site{Path: "entry", Start: 1}}
	q.Propose(a)
	q.Propose(a)
	q.Propose(Proposal{Path: "b", Import: Site{Path: "entry", Start: 2}, Local: true})
	q.Propose(Proposal{Path: "z", Import: Site{Path: "entry", Start: 3}})
	q.commit(func(yield func(string, int) bool) {
		if yield("entry", 3) {
			yield("other", 1)
		}
	})
	if got := q.Pending(); !slices.Equal(got, []string{"other", "z", "b", "a"}) {
		t.Fatalf("with compiler gaps = %v", got)
	}
	q.reserve(1)
	q.commit(nil)
	if got := q.Pending(); !slices.Equal(got, []string{"b", "a", "z"}) {
		t.Fatalf("after gaps cleared = %v", got)
	}
}

// +case=One unresolved package import promotes every matching file once.
// A later duplicate cannot outweigh a different site or add a candidate.
// +link=component://docs/engine.md#根据导入事实调度
func TestMissingModuleFanout(t *testing.T) {
	q := newQueue(nil, func(string) bool { return true })
	for _, path := range []string{"x", "y"} {
		q.Propose(Proposal{Path: path, Import: Site{Path: "main", Start: 1}})
	}
	q.Propose(Proposal{Path: "b", Import: Site{Path: "main", Start: 2}, Local: true})
	q.Propose(Proposal{Path: "a", Import: Site{Path: "other", Start: 1}})
	q.commit(func(yield func(string, int) bool) {
		for _, offset := range []int{1, 1, 2, 3} {
			if !yield("main", offset) {
				return
			}
		}
	})
	if got := q.Pending(); !slices.Equal(got, []string{"b", "x", "y", "a"}) {
		t.Fatalf("rank after fan-out = %v", got)
	}
}

// +case=An import chain outweighs a local name match. Duplicate paths
// still occupy just one slot behind the configuration files.
// +link=component://docs/engine.md#反向查找调用者
func TestRankReverseImports(t *testing.T) {
	q := newQueue(nil, func(string) bool { return true })
	q.Propose(Proposal{Path: "a", Local: true})
	q.Propose(Proposal{Path: "z"})
	q.Propose(Proposal{Path: "z", Dependent: true})
	q.Propose(Proposal{Path: "config", Manifest: true})
	q.rank()
	if got := q.Pending(); !slices.Equal(got, []string{"config", "z", "a"}) {
		t.Fatalf("candidates=%v", got)
	}
}
