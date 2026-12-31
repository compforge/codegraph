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
	want := []cg.Community{{Members: []string{"a", "b", "hub"}, Representative: "hub", InternalEdges: 2, InternalWeight: 2}, {Members: []string{"solo"}}, {Members: []string{"z"}}}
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
			want[i].InternalWeight--
		} else {
			want[i].Members = append(slices.Clone(c.Members), "x")
			want[i].InternalEdges++
			want[i].InternalWeight++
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
		{Members: []string{"a", "b", "x"}, Representative: "a", InternalEdges: 3, BoundaryEdges: 2, InternalWeight: 3, BoundaryWeight: 2,
			AssignedLinks: []cg.CommunityLink{link("a", "b"), link("a", "x"), link("b", "x")}},
		{Members: []string{"c", "d", "x"}, Representative: "c", InternalEdges: 3, BoundaryEdges: 2, InternalWeight: 3, BoundaryWeight: 2,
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
	if split.Communities[1].InternalEdges != 3 || split.Communities[1].InternalWeight != 3 || len(split.Communities[1].AssignedLinks) != 2 {
		t.Fatal(split)
	}
}

func TestCommunityAlgorithmOptions(t *testing.T) {
	for _, opts := range []cg.CommunityOptions{
		{Policy: cg.CommunityPolicy{MaxOverlapRatio: -1}},
		{Policy: cg.CommunityPolicy{MaxOverlapRatio: 1.1}},
		{Policy: cg.CommunityPolicy{MaxOverlapRatio: math.NaN()}},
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

// +case=A shared hub can belong to many groups when no pair exceeds the limit.
func TestCommunityOverlap(t *testing.T) {
	ids := []string{"a", "b", "c", "h", "z"}
	links := []cg.CommunityLink{{Source: "a", Target: "h"}, {Source: "b", Target: "h"}, {Source: "c", Target: "h"}}
	opts := cg.CommunityOptions{Algorithm: cg.LinkCommunities{}}
	for _, tc := range []struct {
		limit float64
		want  int
	}{{0, 3}, {1, 3}, {0.5, 3}, {0.49, 1}} {
		opts.Policy.MaxOverlapRatio = tc.limit
		got, err := cg.DiscoverCommunitiesWithOptions(t.Context(), ids, links, opts)
		if err != nil || len(got.Communities) != tc.want+1 || len(got.Memberships()["h"]) != tc.want || len(got.Memberships()) != len(ids) {
			t.Fatal(tc, got, err)
		}
		var assigned []cg.CommunityLink
		for _, c := range got.Communities {
			assigned = append(assigned, c.AssignedLinks...)
		}
		if !slices.Equal(assigned, links) || !slices.Equal(got.Communities[tc.want].Members, []string{"z"}) {
			t.Fatal(got)
		}
		reversed := slices.Clone(links)
		slices.Reverse(reversed)
		again, err := cg.DiscoverCommunitiesWithOptions(t.Context(), ids, reversed, opts)
		if err != nil || !reflect.DeepEqual(got, again) {
			t.Fatal(again, err)
		}
	}
}

// +case=Strengthening the bridge between two triangles changes the
// boundary weight but leaves the unweighted Leiden partition intact.
// +link=component://docs/backend/query.md#从选定关系发现社区
func TestCommunityLeidenUsesTopology(t *testing.T) {
	ids := []string{"a", "b", "c", "d", "e", "f"}
	links := []cg.CommunityLink{
		{Source: "a", Target: "b"}, {Source: "b", Target: "c"}, {Source: "c", Target: "a"},
		{Source: "d", Target: "e"}, {Source: "e", Target: "f"}, {Source: "f", Target: "d"},
	}
	for _, weight := range []float64{1, 100} {
		bridge := cg.CommunityLink{Source: "c", Target: "d", Weight: weight, Confidence: cg.Speculative}
		got, err := cg.DiscoverCommunities(t.Context(), ids, append(links, bridge))
		if err != nil || len(got) != 2 {
			t.Fatal(weight, got, err)
		}
		for i, c := range got {
			if !slices.Equal(c.Members, ids[3*i:3*i+3]) || c.InternalWeight != 3 || c.BoundaryWeight != weight/4 {
				t.Fatalf("bridge=%g community=%+v", weight, c)
			}
		}
	}
}

func TestCommunityLinkWeight(t *testing.T) {
	for confidence, want := range map[cg.Confidence]float64{"": 4, cg.Exact: 4, cg.Constrained: 3, cg.Speculative: 1} {
		e := cg.CommunityLink{Weight: 4, Confidence: confidence}
		if e.EffectiveWeight() != want {
			t.Fatal(e)
		}
	}
	ids := []string{"a", "b", "h"}
	links := []cg.CommunityLink{
		{Source: "a", Target: "h", Weight: 4, Confidence: cg.Speculative},
		{Source: "h", Target: "a", Weight: 3, Confidence: cg.Constrained},
		{Source: "b", Target: "h"},
	}
	opts := cg.CommunityOptions{Algorithm: cg.LinkCommunities{MinSimilarity: 0.3}}
	for range 2 {
		got, err := cg.DiscoverCommunitiesWithOptions(t.Context(), ids, links, opts)
		if err != nil || len(got.Communities) != 2 || !slices.Equal(got.Communities[0].AssignedLinks, []cg.CommunityLink{{Source: "a", Target: "h", Weight: 2.25}}) {
			t.Fatal(got, err)
		}
		slices.Reverse(links)
	}
	equal, err := cg.DiscoverCommunitiesWithOptions(t.Context(), ids, []cg.CommunityLink{links[0], links[2]}, opts)
	if err != nil || len(equal.Communities) != 1 {
		t.Fatal(equal, err)
	}
	for _, e := range []cg.CommunityLink{{Weight: -1}, {Weight: math.NaN()}, {Weight: math.Inf(1)}, {Confidence: "invalid"}} {
		e.Source, e.Target = "a", "b"
		if got, err := cg.DiscoverCommunities(t.Context(), ids, []cg.CommunityLink{e}); err == nil || got != nil {
			t.Fatal(e, got, err)
		}
	}
}

func TestCommunitySummaryDoesNotRoundWeights(t *testing.T) {
	ids := []string{"a", "b", "h"}
	links := []cg.CommunityLink{{Source: "a", Target: "h", Weight: math.Pi}, {Source: "b", Target: "h"}}
	if got, err := cg.DiscoverCommunities(t.Context(), ids, links); err != nil || len(got) != 1 || got[0].InternalWeight != math.Pi+1 || got[0].Representative != "h" {
		t.Fatal(got, err)
	}
	if _, err := cg.DiscoverCommunitiesWithOptions(t.Context(), ids, links, cg.CommunityOptions{Algorithm: cg.LinkCommunities{}}); err != nil {
		t.Fatal(err)
	}
}

// +case=Summaries retain the effective weights of contracted links.
func TestCommunityLeidenAfterContraction(t *testing.T) {
	owner := map[string]string{"a1": "a", "a2": "a", "b": "b", "c": "c", "d": "d", "e": "isolated"}
	links := []cg.CommunityLink{
		{Source: "a1", Target: "b", Weight: 200},
		{Source: "a2", Target: "b", Weight: 200, Confidence: cg.Constrained},
		{Source: "b", Target: "c"},
		{Source: "c", Target: "d", Weight: math.Pi},
	}
	ids, contracted, err := cg.ContractCommunities(t.Context(), owner, links)
	if err != nil {
		t.Fatal(err)
	}
	want := []cg.Community{
		{Members: []string{"a", "b"}, Representative: "a", InternalEdges: 1, InternalWeight: 350, BoundaryEdges: 1, BoundaryWeight: 1},
		{Members: []string{"c", "d"}, Representative: "c", InternalEdges: 1, InternalWeight: math.Pi, BoundaryEdges: 1, BoundaryWeight: 1},
		{Members: []string{"isolated"}},
	}
	for range 2 {
		got, err := cg.DiscoverCommunities(t.Context(), ids, contracted)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("communities=%+v err=%v", got, err)
		}
		slices.Reverse(ids)
		slices.Reverse(contracted)
	}
}

// +case=Disjoint pairs retain their own strengths even when their ratio
// cannot be represented as a float64.
func TestCommunityLeidenIndependentScales(t *testing.T) {
	ids := []string{"a", "b", "c", "d"}
	links := []cg.CommunityLink{
		{Source: "a", Target: "b", Weight: math.SmallestNonzeroFloat64},
		{Source: "c", Target: "d", Weight: math.MaxFloat64},
	}
	got, err := cg.DiscoverCommunities(t.Context(), ids, links)
	if err != nil || len(got) != 2 || got[0].InternalWeight != links[0].Weight || got[1].InternalWeight != links[1].Weight {
		t.Fatal(got, err)
	}
	opts := cg.CommunityOptions{Algorithm: cg.LinkCommunities{}}
	if _, err := cg.DiscoverCommunitiesWithOptions(t.Context(), ids, links, opts); err == nil {
		t.Fatal("link similarity accepted a weight that underflows during normalization")
	}
}

func TestCommunityUniformScale(t *testing.T) {
	ids := []string{"a", "b", "h"}
	for _, weight := range []float64{math.SmallestNonzeroFloat64, math.MaxFloat64 / 2} {
		links := []cg.CommunityLink{{Source: "a", Target: "h", Weight: weight}, {Source: "b", Target: "h", Weight: weight}}
		groups, err := cg.DiscoverCommunities(t.Context(), ids, links)
		if err != nil || len(groups) != 1 || groups[0].InternalWeight != 2*weight {
			t.Fatal(weight, groups, err)
		}
		opts := cg.CommunityOptions{Algorithm: cg.LinkCommunities{MinSimilarity: 1.0 / 3}}
		got, err := cg.DiscoverCommunitiesWithOptions(t.Context(), ids, links, opts)
		if err != nil || len(got.Communities) != 1 || got.Communities[0].InternalWeight != 2*weight || !slices.Equal(got.Communities[0].AssignedLinks, links) {
			t.Fatal(weight, got, err)
		}
	}
}

// +case=Each vertex has two neighbors. Only the strongest internal pair
// determines the two candidates for representative. The lower ID wins.
func TestCommunityWeightedRepresentative(t *testing.T) {
	ids := []string{"c", "b", "a"}
	links := []cg.CommunityLink{
		{Source: "a", Target: "b"},
		{Source: "c", Target: "a"},
		{Source: "c", Target: "b", Weight: 4, Confidence: cg.Constrained},
		{Source: "b", Target: "c", Weight: 8, Confidence: cg.Speculative},
	}
	for _, alg := range []cg.CommunityAlgorithm{cg.Leiden{}, cg.LinkCommunities{MinSimilarity: 0.1}} {
		result, err := cg.DiscoverCommunitiesWithOptions(t.Context(), ids, links, cg.CommunityOptions{Algorithm: alg})
		if err != nil || len(result.Communities) != 1 {
			t.Fatal(alg, result, err)
		}
		c := result.Communities[0]
		if c.InternalEdges != 3 || c.InternalWeight != 5 || c.BoundaryWeight != 0 || c.Representative != "b" {
			t.Fatal(alg, c)
		}
	}
}

// +case=Repeated evidence for one pair contributes once, while two distinct
// pairs contribute additively to a contracted edge.
func TestContractCommunities(t *testing.T) {
	owner := map[string]string{"a": "Y", "b": "X", "c": "X", "d": "Y", "e": "Z", "f": "I"}
	links := []cg.CommunityLink{
		{Source: "a", Target: "b", Weight: 4, Confidence: cg.Constrained},
		{Source: "b", Target: "a", Weight: 8, Confidence: cg.Speculative},
		{Source: "c", Target: "d", Weight: 2},
		{Source: "e", Target: "a", Confidence: cg.Speculative},
		{Source: "b", Target: "c", Weight: 20},
		{Source: "f", Target: "f"}, {Source: "f", Target: "outside"},
	}
	want := []cg.CommunityLink{{Source: "X", Target: "Y", Weight: 5}, {Source: "Y", Target: "Z", Weight: 0.25}}
	for range 2 {
		ids, edges, err := cg.ContractCommunities(t.Context(), owner, links)
		if err != nil || !slices.Equal(ids, []string{"I", "X", "Y", "Z"}) || !slices.Equal(edges, want) {
			t.Fatal(ids, edges, err)
		}
		got, err := cg.DiscoverCommunities(t.Context(), ids, edges)
		if err != nil || len(got) != 2 || !slices.Equal(got[0].Members, []string{"I"}) || got[1].InternalWeight != 5.25 || got[1].Representative != "Y" {
			t.Fatal(got, err)
		}
		slices.Reverse(links)
	}
}

func TestCommunityWeightErrors(t *testing.T) {
	ids := []string{"a", "b", "h"}
	owner := map[string]string{"a": "X", "b": "X", "h": "Y"}
	links := []cg.CommunityLink{{Source: "a", Target: "h", Weight: math.MaxFloat64}, {Source: "b", Target: "h", Weight: math.MaxFloat64}}
	opts := cg.CommunityOptions{Algorithm: cg.LinkCommunities{MinSimilarity: 1.0 / 3}}
	if got, err := cg.DiscoverCommunitiesWithOptions(t.Context(), ids, links, opts); err == nil || got.Communities != nil {
		t.Fatal(got, err)
	}
	for _, w := range []float64{math.MaxFloat64, math.NaN(), -1} {
		links[0].Weight = w
		if ids, out, err := cg.ContractCommunities(t.Context(), owner, links); err == nil || ids != nil || out != nil {
			t.Fatal(ids, out, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if ids, out, err := cg.ContractCommunities(ctx, owner, nil); !errors.Is(err, context.Canceled) || ids != nil || out != nil {
		t.Fatal(ids, out, err)
	}
}
