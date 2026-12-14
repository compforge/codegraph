package graphstore

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"

	"github.com/FlavioCFOliveira/GoGraph/ds"
	"github.com/FlavioCFOliveira/GoGraph/graph"
	"github.com/compforge/codegraph/pkg"
)

type linkPair struct{ a, b int }

func linkAt(i int, j graph.NodeID) linkPair {
	return linkPair{min(i, int(j)), max(i, int(j))}
}

// A fixed cut of the single-linkage hierarchy of Ahn, Bagrow & Lehmann
// (doi:10.1038/nature09182). Union qualifying incident pairs directly so a
// high-degree node does not require materializing a quadratic line graph.
func linkCommunities(ctx context.Context, nodes []string, adj [][]graph.NodeID, algorithm pkg.LinkCommunities, policy pkg.CommunityPolicy) (pkg.CommunityResult, error) {
	if len(policy.Nets) != 0 || policy.AllowMove != nil {
		return pkg.CommunityResult{}, fmt.Errorf("community refinement requires a disjoint vertex partition")
	}
	threshold := algorithm.MinSimilarity
	if threshold == 0 {
		threshold = 0.5
	}
	if math.IsNaN(threshold) || threshold < 0 || threshold > 1 {
		return pkg.CommunityResult{}, fmt.Errorf("invalid link similarity threshold %g", threshold)
	}

	sets := ds.New[linkPair]()
	for i, row := range adj {
		for k, a := range row {
			if err := ctx.Err(); err != nil {
				return pkg.CommunityResult{}, err
			}
			left := linkAt(i, a)
			// Keeping every edge with a single membership per node forces
			// connected components, independent of the similarity threshold.
			if policy.MaxMemberships == 1 {
				sets.Union(left, linkAt(i, row[0]))
				continue
			}
			for _, b := range row[:k] {
				right := linkAt(i, b)
				if !sets.Connected(left, right) && endpointSimilarity(adj, a, b) >= threshold {
					sets.Union(left, right)
				}
			}
		}
	}

	if policy.MaxMemberships > 1 {
		if err := limitMemberships(ctx, adj, sets, policy.MaxMemberships); err != nil {
			return pkg.CommunityResult{}, err
		}
	}
	return linkCover(ctx, nodes, adj, sets)
}

// Merging incident groups only decreases memberships, so previously
// processed nodes stay within the limit.
// +spec=A positive membership cap is enforced by joining groups, never by dropping links or members.
// +link=component://docs/query.md
func limitMemberships(ctx context.Context, adj [][]graph.NodeID, sets *ds.UnionFind[linkPair], limit int) error {
	for i, row := range adj {
		if len(row) <= limit {
			continue
		}
		roots := make(map[linkPair]struct{})
		for _, j := range row {
			roots[sets.Find(linkAt(i, j))] = struct{}{}
		}
		excess := len(roots) - limit
		if excess <= 0 {
			continue
		}
		joins, err := incidentJoins(ctx, adj, row)
		if err != nil {
			return err
		}
		for _, join := range joins {
			if sets.Union(linkAt(i, join.a), linkAt(i, join.b)) {
				excess--
				if excess == 0 {
					break
				}
			}
		}
	}
	return nil
}

func linkCover(ctx context.Context, nodes []string, adj [][]graph.NodeID, sets *ds.UnionFind[linkPair]) (pkg.CommunityResult, error) {
	// Visit each pair once in endpoint order. A node can be incident to
	// several groups, including groups with the same representative.
	var groups []pkg.Community
	positions := map[linkPair]int{}
	for i, row := range adj {
		if err := ctx.Err(); err != nil {
			return pkg.CommunityResult{}, err
		}
		if len(row) == 0 {
			groups = append(groups, pkg.Community{Members: []string{nodes[i]}})
		}
		for _, j := range row {
			if i >= int(j) {
				continue
			}
			root := sets.Find(linkAt(i, j))
			pos, found := positions[root]
			if !found {
				pos = len(groups)
				positions[root] = pos
				groups = append(groups, pkg.Community{})
			}
			c := &groups[pos]
			c.AssignedLinks = append(c.AssignedLinks, pkg.CommunityLink{Source: nodes[i], Target: nodes[j]})
			c.Members = append(c.Members, nodes[i], nodes[j])
		}
	}
	for i := range groups {
		if err := ctx.Err(); err != nil {
			return pkg.CommunityResult{}, err
		}
		c := &groups[i]
		slices.Sort(c.Members)
		c.Members = slices.Compact(c.Members)
		// Topology is induced by the members. A link between two shared
		// members can be internal here but assigned to a different group.
		best := 0
		for _, id := range c.Members {
			if err := ctx.Err(); err != nil {
				return pkg.CommunityResult{}, err
			}
			idx, _ := slices.BinarySearch(nodes, id)
			degree := 0
			for _, j := range adj[idx] {
				if _, ok := slices.BinarySearch(c.Members, nodes[j]); ok {
					degree++
				}
			}
			c.InternalEdges += degree
			c.BoundaryEdges += len(adj[idx]) - degree
			if degree > best {
				best, c.Representative = degree, id
			}
		}
		c.InternalEdges /= 2
	}
	return pkg.CommunityResult{Communities: groups}, nil
}

// Compare the closed neighbourhoods of the two non-shared endpoints.
// The rows exclude self, so a direct a-b link contributes both a and b.
func endpointSimilarity(adj [][]graph.NodeID, a, b graph.NodeID) float64 {
	x, y := adj[a], adj[b]
	common := 0
	if _, linked := slices.BinarySearch(x, b); linked {
		common = 2
	}
	for i, j := 0, 0; i < len(x) && j < len(y); {
		switch {
		case x[i] < y[j]:
			i++
		case x[i] > y[j]:
			j++
		default:
			common++
			i++
			j++
		}
	}
	return float64(common) / float64(len(x)+len(y)+2-common)
}

type linkJoin struct {
	a, b  graph.NodeID
	score float64
}

// A maximum spanning tree preserves the connected components at every
// single-linkage threshold. Prim's algorithm needs only linear scratch
// space even when a hub has quadratically many pairs of incident edges.
func incidentJoins(ctx context.Context, adj [][]graph.NodeID, row []graph.NodeID) ([]linkJoin, error) {
	best := make([]linkJoin, len(row))
	joins := make([]linkJoin, 0, len(row)-1)
	current := 0
	for len(joins) < len(row)-1 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		best[current].score = -1 // already in the tree
		next := -1
		for j, b := range row {
			if best[j].score < 0 {
				continue
			}
			if score := endpointSimilarity(adj, row[current], b); score > best[j].score {
				best[j] = linkJoin{row[current], b, score}
			}
			if next < 0 || best[j].score > best[next].score {
				next = j
			}
		}
		joins = append(joins, best[next])
		current = next
	}
	slices.SortStableFunc(joins, func(a, b linkJoin) int { return cmp.Compare(b.score, a.score) })
	return joins, nil
}
