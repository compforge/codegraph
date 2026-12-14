package community

import (
	"slices"
	"testing"

	"github.com/FlavioCFOliveira/GoGraph/graph"
	"github.com/compforge/codegraph/pkg"
)

func TestRefinementKeepsSourceConnected(t *testing.T) {
	// Removing b would split a-b-c even though it has as many neighbours in d-e.
	nodes := []string{"a", "b", "c", "d", "e"}
	index := map[string]int{"a": 0, "b": 1, "c": 2, "d": 3, "e": 4}
	adj := [][]graph.NodeID{{1}, {0, 2, 3, 4}, {1}, {1, 4}, {1, 3}}
	labels := []int{0, 0, 0, 1, 1}
	policy := pkg.CommunityPolicy{Nets: [][]string{{"b", "d", "e"}}}
	before, after, err := refineCommunities(t.Context(), nodes, index, unitProjection(adj), labels, policy)
	if err != nil || before != 1 || after != 1 || labels[1] != 0 {
		t.Fatal(labels, before, after, err)
	}
	adj[0], adj[2] = []graph.NodeID{1, 2}, []graph.NodeID{0, 1}
	before, after, err = refineCommunities(t.Context(), nodes, index, unitProjection(adj), labels, policy)
	if err != nil || before != 1 || after != 0 || labels[1] != 1 {
		t.Fatal(labels, before, after, err)
	}
}

func TestRefinementRanksMovesAndUpdatesMembership(t *testing.T) {
	// a prefers the group of d over e. A veto redirects it to e. The
	// proposal for b must see that e already contains a.
	nodes := []string{"a", "b", "c", "d", "e", "f", "g"}
	index := map[string]int{"a": 0, "b": 1, "c": 2, "d": 3, "e": 4, "f": 5, "g": 6}
	adj := [][]graph.NodeID{{2, 3, 4}, {2, 4}, {0, 1}, {0, 5, 6}, {0, 1}, {3}, {3}}
	labels := []int{0, 0, 0, 1, 2, 1, 1}
	var proposals []string
	policy := pkg.CommunityPolicy{
		Nets: [][]string{{"a", "d"}, {"a", "f"}, {"a", "d", "f"}, {"a", "e"}, {"b", "e"}, {"a", "b", "e"}},
		AllowMove: func(id string, dest []string) bool {
			proposals = append(proposals, id+":"+dest[0])
			return slices.Contains(dest, "e")
		},
	}
	before, after, err := refineCommunities(t.Context(), nodes, index, unitProjection(adj), labels, policy)
	if err != nil || before != 6 || after != 3 || !slices.Equal(labels, []int{2, 2, 0, 1, 2, 1, 1}) || !slices.Equal(proposals, []string{"a:d", "a:e", "b:a"}) {
		t.Fatal(labels, proposals, before, after, err)
	}
}

func unitProjection(adj [][]graph.NodeID) projection {
	g := projection{adj: adj, largest: 1, weights: map[linkPair]float64{}}
	for i, row := range adj {
		for _, j := range row {
			g.weights[linkAt(i, j)] = 1
		}
	}
	return g
}

func TestRefinementPreservesStrongLink(t *testing.T) {
	g := unitProjection([][]graph.NodeID{{1, 2, 3}, {0}, {0, 3}, {0, 2}})
	g.weights[linkAt(0, 1)] = 3
	g.largest = 3
	if got := g.candidateMoves(0, []int{0, 0, 1, 1}, 0, []netCounts{{0: 1, 1: 2}}); len(got) != 0 {
		t.Fatal("two weak links must not displace a stronger internal link", got)
	}
}
