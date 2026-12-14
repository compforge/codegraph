package codegraph_test

import (
	"context"
	"errors"
	"fmt"
	"math"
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

// +case=Two dense regions share a boundary node. A net can break the tie without adding a graph edge.
func TestCommunityConnectivity(t *testing.T) {
	ids := []string{"a", "b", "c", "d", "e", "f", "x"}
	var links []cg.CommunityLink
	for _, pair := range []string{"ab", "bc", "ac", "de", "ef", "df", "ax", "dx"} {
		links = append(links, cg.CommunityLink{Source: pair[:1], Target: pair[1:]})
	}
	base, err := cg.DiscoverCommunities(t.Context(), ids, links)
	if err != nil || len(base) != 2 {
		t.Fatal(base, err)
	}
	from, to := base[0], base[1]
	if slices.Contains(to.Members, "x") {
		from, to = to, from
	}
	if len(to.Members) != 3 || !slices.Contains(from.Members, "x") {
		t.Fatal(base)
	}
	net := []string{"x", to.Members[0], "x", "unselected"}
	opts := cg.CommunityOptions{Algorithm: cg.Leiden{}, Policy: cg.CommunityPolicy{Nets: [][]string{net}}}
	want := slices.Clone(base)
	for i, c := range want {
		if slices.Contains(c.Members, "x") {
			want[i].Members = slices.DeleteFunc(slices.Clone(c.Members), func(s string) bool { return s == "x" })
			want[i].InternalEdges--
		} else {
			want[i].Members = append(slices.Clone(c.Members), "x")
			want[i].InternalEdges++
		}
	}
	for range 2 {
		got, err := cg.DiscoverCommunitiesWithOptions(t.Context(), ids, links, opts)
		if err != nil || got.InitialConnectivityCost != 1 || got.ConnectivityCost != 0 || !reflect.DeepEqual(got.Communities, want) {
			t.Fatalf("partition=%+v want=%+v err=%v", got, want, err)
		}
		slices.Reverse(ids)
		slices.Reverse(links)
		slices.Reverse(net)
	}
	// Moving x would split the second net. A zero net gain keeps the original partition.
	balanced := cg.CommunityOptions{Policy: cg.CommunityPolicy{Nets: [][]string{net, {"x", from.Members[0]}}}}
	got, err := cg.DiscoverCommunitiesWithOptions(t.Context(), ids, links, balanced)
	if err != nil || got.InitialConnectivityCost != 1 || got.ConnectivityCost != 1 || !reflect.DeepEqual(got.Communities, base) {
		t.Fatal(got, err)
	}

	calls := 0
	opts.Policy.AllowMove = func(id string, members []string) bool {
		calls++
		if id != "x" || !slices.Equal(members, to.Members) {
			t.Fatalf("unexpected move %q into %v", id, members)
		}
		return false
	}
	got, err = cg.DiscoverCommunitiesWithOptions(t.Context(), ids, links, opts)
	if err != nil || calls != 1 || got.ConnectivityCost != 1 || !reflect.DeepEqual(got.Communities, base) {
		t.Fatal(got, calls, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	opts.Policy.AllowMove = func(string, []string) bool { cancel(); return true }
	got, err = cg.DiscoverCommunitiesWithOptions(ctx, ids, links, opts)
	if !errors.Is(err, context.Canceled) || got.Communities != nil {
		t.Fatal(got, err)
	}
}

func TestCommunityNetsPreserveTopology(t *testing.T) {
	ids := []string{"a", "b", "c", "d", "e", "f", "i", "j", "j"}
	var links []cg.CommunityLink
	for _, pair := range []string{"ab", "bc", "ac", "de", "ef", "df", "ad"} {
		links = append(links, cg.CommunityLink{Source: pair[:1], Target: pair[1:]})
	}
	// The bridge cannot move either endpoint without increasing the cut.
	// Isolates count separately even when they share a net.
	opts := cg.CommunityOptions{Policy: cg.CommunityPolicy{Nets: [][]string{{"a", "d", "i", "j", "j", "outside"}, {"i", "j"}, nil, {"outside"}}}}
	for _, edges := range [][]cg.CommunityLink{links, nil} {
		want, err := cg.DiscoverCommunities(t.Context(), ids, edges)
		if err != nil {
			t.Fatal(err)
		}
		got, err := cg.DiscoverCommunitiesWithOptions(t.Context(), ids, edges, opts)
		if err != nil || got.InitialConnectivityCost != 4 || got.ConnectivityCost != 4 || !reflect.DeepEqual(got.Communities, want) {
			t.Fatal(got, err)
		}
	}
}

// +case=Two triangles share a node but no link. Membership is many-to-many and every projected pair has a single owner.
func TestLinkCommunities(t *testing.T) {
	ids := []string{"a", "b", "x", "c", "d", "z", "x"}
	link := func(a, b string) cg.CommunityLink { return cg.CommunityLink{Source: a, Target: b} }
	links := []cg.CommunityLink{
		link("a", "b"), link("a", "x"), link("b", "x"), link("c", "d"), link("c", "x"), link("x", "d"),
		link("x", "a"), link("a", "b"), link("x", "x"), link("z", "outside"),
	}
	want := []cg.Community{
		{Members: []string{"a", "b", "x"}, Representative: "a", InternalEdges: 3, BoundaryEdges: 2,
			AssignedLinks: []cg.CommunityLink{link("a", "b"), link("a", "x"), link("b", "x")}},
		{Members: []string{"c", "d", "x"}, Representative: "c", InternalEdges: 3, BoundaryEdges: 2,
			AssignedLinks: []cg.CommunityLink{link("c", "d"), link("c", "x"), link("d", "x")}},
		{Members: []string{"z"}},
	}
	opts := cg.CommunityOptions{Algorithm: cg.LinkCommunities{}}
	for range 2 {
		result, err := cg.DiscoverCommunitiesWithOptions(t.Context(), ids, links, opts)
		if err != nil || !reflect.DeepEqual(result.Communities, want) {
			t.Fatal(result, err)
		}
		m := result.Memberships()
		if !slices.Equal(m["x"], []int{0, 1}) || !slices.Equal(m["z"], []int{2}) || len(m) != 6 {
			t.Fatal(m)
		}
		slices.Reverse(ids)
		slices.Reverse(links)
	}
	// The weaker cross-triangle pairs meet the 1/5 threshold exactly.
	opts.Algorithm = cg.LinkCommunities{MinSimilarity: 0.2}
	merged, err := cg.DiscoverCommunitiesWithOptions(t.Context(), ids, links, opts)
	if err != nil || len(merged.Communities) != 2 || len(merged.Communities[0].AssignedLinks) != 6 || merged.Communities[0].BoundaryEdges != 0 {
		t.Fatal(merged, err)
	}
	opts.Algorithm = &cg.LinkCommunities{MinSimilarity: 1}
	split, err := cg.DiscoverCommunitiesWithOptions(t.Context(), ids, links, opts)
	if err != nil || len(split.Communities) != 5 || len(split.Memberships()["x"]) != 2 {
		t.Fatal(split, err)
	}
	// At this cut the base pair is internal to the triangle but owned separately.
	if split.Communities[1].InternalEdges != 3 || len(split.Communities[1].AssignedLinks) != 2 {
		t.Fatal(split)
	}
}

func TestCommunityAlgorithmOptions(t *testing.T) {
	for _, opts := range []cg.CommunityOptions{
		{Policy: cg.CommunityPolicy{MaxMemberships: -1}},
		{Algorithm: (*cg.Leiden)(nil)},
		{Algorithm: (*cg.LinkCommunities)(nil)},
		{Algorithm: cg.LinkCommunities{MinSimilarity: math.NaN()}},
		{Algorithm: cg.LinkCommunities{MinSimilarity: -0.1}},
		{Algorithm: cg.LinkCommunities{MinSimilarity: 1.1}},
		{Algorithm: cg.LinkCommunities{}, Policy: cg.CommunityPolicy{Nets: [][]string{{"x"}}}},
		{Algorithm: cg.LinkCommunities{}, Policy: cg.CommunityPolicy{AllowMove: func(string, []string) bool { return true }}},
	} {
		got, err := cg.DiscoverCommunitiesWithOptions(t.Context(), []string{"x"}, nil, opts)
		if err == nil || got.Communities != nil {
			t.Fatalf("opts=%+v got=%+v err=%v", opts, got, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	opts := cg.CommunityOptions{Algorithm: cg.LinkCommunities{}}
	if got, err := cg.DiscoverCommunitiesWithOptions(ctx, nil, nil, opts); !errors.Is(err, context.Canceled) || got.Communities != nil {
		t.Fatal(got, err)
	}
}

// +case=Bound overlap without discarding weak links or attaching isolated nodes.
func TestCommunityMembershipLimit(t *testing.T) {
	ids := []string{"a", "b", "c", "d", "h", "z"}
	links := []cg.CommunityLink{
		{Source: "a", Target: "h"}, {Source: "b", Target: "h"}, {Source: "c", Target: "h"},
		{Source: "b", Target: "d"}, {Source: "c", Target: "d"},
	}
	opts := cg.CommunityOptions{Algorithm: cg.LinkCommunities{MinSimilarity: 0.8}}
	for _, limit := range []int{0, 2, 1} {
		opts.Policy.MaxMemberships = limit
		got, err := cg.DiscoverCommunitiesWithOptions(t.Context(), ids, links, opts)
		if err != nil {
			t.Fatal(err)
		}
		ms := got.Memberships()
		want := limit
		if limit == 0 {
			want = 3
		}
		if len(ms) != len(ids) || len(ms["h"]) != want || len(ms["z"]) != 1 {
			t.Fatalf("limit=%d memberships=%v", limit, ms)
		}
		if limit == 2 && !slices.Equal(got.Communities[ms["h"][1]].Members, []string{"b", "c", "h"}) {
			t.Fatalf("the two links sharing the most neighbours should merge: %+v", got)
		}
		var assigned int
		for _, c := range got.Communities {
			assigned += len(c.AssignedLinks)
		}
		if assigned != len(links) || len(got.Communities[ms["z"][0]].Members) != 1 {
			t.Fatalf("limit=%d cover=%+v", limit, got)
		}
		for id, positions := range ms {
			if limit > 0 && len(positions) > limit {
				t.Fatalf("limit=%d node=%s communities=%v", limit, id, positions)
			}
		}
		slices.Reverse(ids)
		slices.Reverse(links)
		again, err := cg.DiscoverCommunitiesWithOptions(t.Context(), ids, links, opts)
		if err != nil || !reflect.DeepEqual(got, again) {
			t.Fatal(again, err)
		}
	}
}
