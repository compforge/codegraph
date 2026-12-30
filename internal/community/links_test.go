package community

import (
	"slices"
	"testing"

	"github.com/compforge/codegraph/pkg"
)

// +case=Two individually acceptable intersections can exceed the limit after a union.
func TestRecheckMergedCommunity(t *testing.T) {
	groups := []pkg.Community{
		{Members: []string{"a", "b", "c"}, AssignedLinks: []pkg.CommunityLink{{Source: "a", Target: "b"}, {Source: "a", Target: "c"}}},
		{Members: []string{"b", "d", "e"}, AssignedLinks: []pkg.CommunityLink{{Source: "b", Target: "d"}, {Source: "b", Target: "e"}}},
		{Members: []string{"c", "d", "e"}, AssignedLinks: []pkg.CommunityLink{{Source: "c", Target: "d"}, {Source: "c", Target: "e"}}},
	}
	got, err := mergeOverlaps(t.Context(), groups, 0.5)
	if err != nil || len(got) != 1 || !slices.Equal(got[0].Members, []string{"a", "b", "c", "d", "e"}) || len(got[0].AssignedLinks) != 6 {
		t.Fatal(got, err)
	}
}

func TestProjectionTraversal(t *testing.T) {
	g, err := project(t.Context(), []string{"a", "b", "c"}, []pkg.CommunityLink{
		{Source: "a", Target: "b", Weight: 2},
		{Source: "b", Target: "a", Weight: 3, Confidence: pkg.Constrained},
	})
	if err != nil {
		t.Fatal(err)
	}
	if keys := slices.Collect(g.Nodes()); !slices.Equal(keys, []int{0, 1, 2}) {
		t.Fatal(keys)
	}
	for i := range 2 {
		out, in := slices.Collect(g.Outgoing(i)), slices.Collect(g.Incoming(i))
		if len(out) != 1 || len(in) != 1 || out[0].SourceKey() != i || out[0].TargetKey() != 1-i || out[0].weight != 2.25 || in[0] != (weightedEdge{1 - i, i, 2.25}) {
			t.Fatal(out, in)
		}
	}
	for _, i := range []int{-1, 2, 3} {
		if len(slices.Collect(g.Incoming(i))) != 0 || len(slices.Collect(g.Outgoing(i))) != 0 {
			t.Fatal(i)
		}
	}
}
