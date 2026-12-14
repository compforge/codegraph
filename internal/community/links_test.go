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
