package scheduler

import (
	"slices"
	"testing"
)

// +case=Roots stay ahead of discovered prerequisites. Selected paths remain
// pending until publication and cannot reenter through a cycle.
// +link=component://docs/scheduler.md#根据导入事实调度
func TestQueuePublication(t *testing.T) {
	q := newQueue([]string{"entry", "other", "entry"}, func(path string) bool { return path != "outside" })
	if got := q.reserve(1); !slices.Equal(got, []string{"entry"}) {
		t.Fatalf("first wave = %v", got)
	}
	q.Propose(Proposal{Path: "outside", Manifest: true})
	q.Propose(Proposal{Path: "entry"})
	q.Propose(Proposal{Path: "source"})
	q.Propose(Proposal{Path: "config", Manifest: true})
	if n := q.commit(Feedback{}); n != 1 {
		t.Fatalf("committed %d", n)
	}
	snapshot := q.Pending()
	if !slices.Equal(snapshot, []string{"other", "config", "source"}) {
		t.Fatalf("first publication = %v", snapshot)
	}
	snapshot[0] = "changed"
	if got := q.reserve(4); !slices.Equal(got, []string{"other", "config", "source"}) {
		t.Fatalf("second batch = %v", got)
	}
	q.Propose(Proposal{Path: "entry"})
	q.Propose(Proposal{Path: "source"})
	q.Propose(Proposal{Path: "later"})
	q.Propose(Proposal{Path: "first", Manifest: true})
	if got := q.reserve(4); !slices.Equal(got, []string{"first"}) {
		t.Fatalf("new wave = %v", got)
	}
	if got := q.Pending(); !slices.Equal(got, []string{"other", "config", "source", "first", "later"}) {
		t.Fatalf("before commit = %v", got)
	}
	if n := q.commit(Feedback{}); n != 4 || !slices.Equal(q.Pending(), []string{"later"}) {
		t.Fatalf("committed %d, pending %v", n, q.Pending())
	}
}

func TestExhaustiveQueue(t *testing.T) {
	q := newExhaustiveQueue([]string{"z", "a", "b"}, nil)
	q.Propose(Proposal{Path: "extra", Manifest: true})
	if got := q.reserve(2); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("first wave = %v", got)
	}
	q.commit(Feedback{})
	if got := q.Pending(); !slices.Equal(got, []string{"z"}) {
		t.Fatalf("remaining paths = %v", got)
	}
}
