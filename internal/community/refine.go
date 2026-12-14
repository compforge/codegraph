package community

import (
	"cmp"
	"context"
	"maps"
	"slices"

	"github.com/FlavioCFOliveira/GoGraph/graph"
	"github.com/compforge/codegraph/pkg"
)

// Each incident node shares the same counts for a net. A large net costs
// one entry per membership, without expanding its members into a clique.
type netCounts map[int]int

func refineCommunities(ctx context.Context, nodes []string, index map[string]int, g projection, labels []int, policy pkg.CommunityPolicy) (int, int, error) {
	adj := g.adj
	incident := make([][]netCounts, len(nodes))
	seen := make([]int, len(nodes))
	initial := 0
	for n, net := range policy.Nets {
		counts := netCounts{}
		for _, id := range net {
			if err := ctx.Err(); err != nil {
				return 0, 0, err
			}
			i, ok := index[id]
			if !ok || seen[i] == n+1 {
				continue
			}
			seen[i] = n + 1
			counts[labels[i]]++
			incident[i] = append(incident[i], counts)
		}
		initial += max(0, len(counts)-1)
	}

	// Only a caller with a veto needs the membership of a whole destination.
	var members map[int]map[string]struct{}
	if initial > 0 && policy.AllowMove != nil {
		members = make(map[int]map[string]struct{})
		for i, label := range labels {
			if members[label] == nil {
				members[label] = make(map[string]struct{})
			}
			members[label][nodes[i]] = struct{}{}
		}
	}
	cost := initial
	for i, nets := range incident {
		if err := ctx.Err(); err != nil {
			return 0, 0, err
		}
		if cost == 0 {
			break
		}
		if len(nets) == 0 || len(adj[i]) == 0 {
			continue
		}
		from := labels[i]
		moves := g.candidateMoves(i, labels, from, nets)
		if len(moves) == 0 || !canRemove(ctx, i, adj, labels) {
			continue
		}
		for _, move := range moves {
			if policy.AllowMove != nil {
				if err := ctx.Err(); err != nil {
					return 0, 0, err
				}
				if !policy.AllowMove(nodes[i], slices.Sorted(maps.Keys(members[move.to]))) {
					continue
				}
				delete(members[from], nodes[i])
				members[move.to][nodes[i]] = struct{}{}
			}
			for _, counts := range nets {
				counts[from]--
				counts[move.to]++
			}
			labels[i] = move.to
			cost -= move.gain
			break
		}
	}
	return initial, cost, ctx.Err()
}

type communityMove struct {
	to, gain int
	strength float64
}

func (g projection) candidateMoves(i int, labels []int, from int, nets []netCounts) []communityMove {
	degree := map[int]float64{}
	var targets []int
	for _, j := range g.adj[i] {
		to := labels[j]
		if to != from && degree[to] == 0 {
			targets = append(targets, to)
		}
		degree[to] += g.relativeWeight(i, j)
	}
	var moves []communityMove
	for _, to := range targets {
		if degree[from] == 0 || degree[to] < degree[from] {
			continue
		}
		// A net loses a community when its last member leaves. It gains
		// one when its first member enters.
		gain := 0
		for _, counts := range nets {
			if counts[from] == 1 {
				gain++
			}
			if counts[to] == 0 {
				gain--
			}
		}
		if gain > 0 {
			moves = append(moves, communityMove{to: to, gain: gain, strength: degree[to]})
		}
	}
	// The sorted adjacency breaks remaining ties by smallest neighbouring ID.
	slices.SortStableFunc(moves, func(a, b communityMove) int {
		if a.gain != b.gain {
			return cmp.Compare(b.gain, a.gain)
		}
		return cmp.Compare(b.strength, a.strength)
	})
	return moves
}

// Removing a vertex is safe if its former internal neighbours can still
// reach each other without it. Stop as soon as all have been reached.
func canRemove(ctx context.Context, i int, adj [][]graph.NodeID, labels []int) bool {
	var neighbours []graph.NodeID
	for _, j := range adj[i] {
		if labels[j] == labels[i] {
			neighbours = append(neighbours, j)
		}
	}
	if len(neighbours) < 2 {
		return true
	}
	queue := []graph.NodeID{neighbours[0]}
	visited := map[graph.NodeID]bool{graph.NodeID(i): true, neighbours[0]: true}
	remaining := len(neighbours) - 1
	for len(queue) > 0 && ctx.Err() == nil {
		for _, j := range adj[queue[0]] {
			if visited[j] || labels[j] != labels[i] {
				continue
			}
			visited[j] = true
			if _, ok := slices.BinarySearch(neighbours, j); ok {
				remaining--
				if remaining == 0 {
					return true
				}
			}
			queue = append(queue, j)
		}
		queue = queue[1:]
	}
	return false
}
