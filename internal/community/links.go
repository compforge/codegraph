package community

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

// A fixed cut of the single-linkage hierarchy of Ahn, Bagrow & Lehmann
// (doi:10.1038/nature09182). Union qualifying incident pairs directly so a
// high-degree node does not require materializing a quadratic line graph.
func linkCommunities(ctx context.Context, nodes []string, g projection, algorithm pkg.LinkCommunities, policy pkg.CommunityPolicy) (pkg.CommunityResult, error) {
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
	rows := closedNeighborhoods(g)
	for i, row := range g.adj {
		for k, a := range row {
			if err := ctx.Err(); err != nil {
				return pkg.CommunityResult{}, err
			}
			left := linkAt(i, a)
			for _, b := range row[:k] {
				right := linkAt(i, b)
				if !sets.Connected(left, right) && endpointSimilarity(rows[a], rows[b]) >= threshold {
					sets.Union(left, right)
				}
			}
		}
	}

	return linkCover(ctx, nodes, g, sets, policy.MaxOverlapRatio)
}

func linkCover(ctx context.Context, nodes []string, g projection, sets *ds.UnionFind[linkPair], limit float64) (pkg.CommunityResult, error) {
	// Visit each pair once in endpoint order. A node can be incident to
	// several groups, including groups with the same representative.
	var groups []pkg.Community
	positions := map[linkPair]int{}
	for i, row := range g.adj {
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
			link := pkg.CommunityLink{Source: nodes[i], Target: nodes[j]}
			if w := g.weight(i, j); w != 1 {
				link.Weight = w
			}
			c.AssignedLinks = append(c.AssignedLinks, link)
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
	}
	if limit > 0 && limit < 1 {
		var err error
		groups, err = mergeOverlaps(ctx, groups, limit)
		if err != nil {
			return pkg.CommunityResult{}, err
		}
	}
	for i := range groups {
		c := &groups[i]
		// Topology is induced by the members. A link between two shared
		// members can be internal here but assigned to a different group.
		best := 0
		for _, id := range c.Members {
			if err := ctx.Err(); err != nil {
				return pkg.CommunityResult{}, err
			}
			idx, _ := slices.BinarySearch(nodes, id)
			degree := 0
			for _, j := range g.adj[idx] {
				if _, ok := slices.BinarySearch(c.Members, nodes[j]); ok {
					degree++
				}
			}
			c.InternalEdges += degree
			c.BoundaryEdges += len(g.adj[idx]) - degree
			if degree > best {
				best, c.Representative = degree, id
			}
		}
		c.InternalEdges /= 2
	}
	return pkg.CommunityResult{Communities: groups}, nil
}

type neighbor struct {
	id     graph.NodeID
	weight float64
}

// The diagonal uses the mean incident weight. Unit weights recover ordinary
// closed neighborhoods, and scaling every link leaves similarity unchanged.
func closedNeighborhoods(g projection) [][]neighbor {
	rows := make([][]neighbor, len(g.adj))
	for i, row := range g.adj {
		if len(row) == 0 {
			continue
		}
		r := make([]neighbor, len(row)+1)
		self, _ := slices.BinarySearch(row, graph.NodeID(i))
		var mean float64
		for k, j := range row {
			w := g.relativeWeight(i, j)
			mean += (w - mean) / float64(k+1)
			if k >= self {
				k++
			}
			r[k] = neighbor{j, w}
		}
		r[self] = neighbor{graph.NodeID(i), mean}
		rows[i] = r
	}
	return rows
}

// Weighted Jaccard on the non-shared endpoints of incident links.
func endpointSimilarity(x, y []neighbor) float64 {
	var common, union float64
	for len(x) > 0 || len(y) > 0 {
		switch {
		case len(y) == 0 || len(x) > 0 && x[0].id < y[0].id:
			union += x[0].weight
			x = x[1:]
		case len(x) == 0 || y[0].id < x[0].id:
			union += y[0].weight
			y = y[1:]
		default:
			common += min(x[0].weight, y[0].weight)
			union += max(x[0].weight, y[0].weight)
			x, y = x[1:], y[1:]
		}
	}
	return common / union
}

// +spec=Merge only above the overlap limit. Recheck the union against all
// previous groups because each may share different members with the union.
// +link=component://docs/query.md
func mergeOverlaps(ctx context.Context, groups []pkg.Community, limit float64) ([]pkg.Community, error) {
	// Process groups in canonical link order. Only earlier groups that share
	// a member can be candidates. No pairwise similarity matrix is needed.
	index := make(map[string]map[int]struct{})
	for i := range groups {
		c := &groups[i]
		if len(c.AssignedLinks) == 0 {
			continue
		}
		merged := false
		for {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			counts := make(map[int]int)
			for _, id := range c.Members {
				for j := range index[id] {
					counts[j]++
				}
			}
			best, score := -1, limit
			for j, n := range counts {
				ratio := float64(n) / float64(min(len(c.Members), len(groups[j].Members)))
				if ratio > limit && (ratio > score || ratio == score && j < best) {
					best, score = j, ratio
				}
			}
			if best < 0 {
				break
			}
			other := &groups[best]
			for _, id := range other.Members {
				delete(index[id], best)
			}
			c.Members = append(c.Members, other.Members...)
			slices.Sort(c.Members)
			c.Members = slices.Compact(c.Members)
			c.AssignedLinks = append(c.AssignedLinks, other.AssignedLinks...)
			*other = pkg.Community{}
			merged = true
		}
		if merged {
			slices.SortFunc(c.AssignedLinks, func(a, b pkg.CommunityLink) int {
				if a.Source != b.Source {
					return cmp.Compare(a.Source, b.Source)
				}
				return cmp.Compare(a.Target, b.Target)
			})
		}
		for _, id := range c.Members {
			if index[id] == nil {
				index[id] = map[int]struct{}{}
			}
			index[id][i] = struct{}{}
		}
	}
	return slices.DeleteFunc(groups, func(c pkg.Community) bool { return len(c.Members) == 0 }), nil
}
