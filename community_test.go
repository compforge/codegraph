package codegraph_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"

	cg "github.com/compforge/codegraph"
)

func TestCommunityProjection(t *testing.T) {
	ids := []string{"z", "a", "hub", "b", "a", "solo"}
	links := []cg.CommunityLink{{Source: "a", Target: "hub"}, {Source: "hub", Target: "a"}, {Source: "b", Target: "hub"}, {Source: "b", Target: "hub"}, {Source: "z", Target: "z"}, {Source: "z", Target: "outside"}}
	want := []cg.Community{{Members: []string{"a", "b", "hub"}, Representative: "hub", InternalEdges: 2}, {Members: []string{"solo"}}, {Members: []string{"z"}}}
	for range 2 {
		got, err := cg.DiscoverCommunities(t.Context(), ids, links)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("communities=%+v err=%v", got, err)
		}
		slices.Reverse(ids)
		slices.Reverse(links)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := cg.DiscoverCommunities(ctx, nil, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	got, err := cg.DiscoverCommunities(t.Context(), ids, nil)
	if err != nil || len(got) != 5 {
		t.Fatal(got, err)
	}
}

// +case=Eight dense regions remain separate across seven bridge edges.
func TestCommunityBridges(t *testing.T) {
	var ids []string
	var links []cg.CommunityLink
	for i := range 100 {
		id := fmt.Sprintf("%02d", i)
		for j, other := range ids {
			if i*8/100 == j*8/100 || j == i-1 {
				links = append(links, cg.CommunityLink{Source: other, Target: id})
			}
		}
		ids = append(ids, id)
	}
	got, err := cg.DiscoverCommunities(t.Context(), ids, links)
	if err != nil || len(got) != 8 {
		t.Fatal(got, err)
	}
	for i, c := range got {
		n := len(c.Members)
		if n < 12 || n > 13 || c.InternalEdges != n*(n-1)/2 || c.BoundaryEdges != min(2, 1+i, len(got)-i) || c.Representative != c.Members[0] {
			t.Fatal(c)
		}
	}
}

func TestDirectoryLevels(t *testing.T) {
	got := slices.Collect(cg.DirectoryLevels([]string{"a/b", "a", "c"}))
	if len(got) != 3 || got[0]["a/b"] != "a/b" || got[1]["a/b"] != "a" || got[1]["c"] != "c" || got[2]["a"] != "." {
		t.Fatal(got)
	}
}
