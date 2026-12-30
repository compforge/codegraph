package scheduler

import (
	"slices"
	"testing"

	"github.com/compforge/codegraph/pkg"
)

// +case=Revisiting an import cannot inflate its score. Compiler feedback
// applies only to the matching site and expires on the next publication.
// +link=component://docs/engine.md#根据导入事实调度
func TestRankByCurrentEvidence(t *testing.T) {
	q := New([]string{"entry", "other"}, func(string) bool { return true })
	q.Next(1)
	a := Proposal{Path: "a", Import: Site{Path: "entry", Start: 1}}
	q.Propose(a)
	q.Propose(a)
	q.Propose(Proposal{Path: "b", Import: Site{Path: "entry", Start: 2}, Local: true})
	q.Propose(Proposal{Path: "z", Import: Site{Path: "entry", Start: 3}})
	q.Commit([]pkg.Diagnostic{
		{Code: "unresolved_import", Location: pkg.Location{Path: "entry", StartByte: 3}},
		{Code: "unresolved_import", Location: pkg.Location{Path: "other", StartByte: 1}},
		{Code: "unresolved_call", Location: pkg.Location{Path: "entry", StartByte: 1}},
	})
	if got := q.Pending(); !slices.Equal(got, []string{"other", "z", "b", "a"}) {
		t.Fatalf("with compiler gaps = %v", got)
	}
	q.Next(1)
	q.Commit(nil)
	if got := q.Pending(); !slices.Equal(got, []string{"b", "a", "z"}) {
		t.Fatalf("after gaps cleared = %v", got)
	}
}
