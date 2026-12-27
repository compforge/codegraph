// Package community discovers vertex partitions and overlapping link communities
// from selected IDs and relation endpoints.
package community

import (
	"context"
	"fmt"
	"math"
	"slices"

	"github.com/FlavioCFOliveira/GoGraph/graph"
	"github.com/compforge/codegraph/pkg"
)

// Discover projects selected IDs onto a sorted, simple undirected graph.
// Only the vertex partitioner needs a CSR or a single label per node.
func Discover(ctx context.Context, ids []string, links []pkg.CommunityLink, opts pkg.CommunityOptions) (pkg.CommunityResult, error) {
	if err := ctx.Err(); err != nil {
		return pkg.CommunityResult{}, err
	}
	if r := opts.Policy.MaxOverlapRatio; !(r >= 0 && r <= 1) {
		return pkg.CommunityResult{}, fmt.Errorf("MaxOverlapRatio must be in [0, 1], got %g", r)
	}
	nodes := slices.Clone(ids)
	slices.Sort(nodes)
	nodes = slices.Compact(nodes)
	g, err := project(ctx, nodes, links)
	if err != nil {
		return pkg.CommunityResult{}, err
	}
	// Rescale only arithmetic. AssignedLinks retains the caller's units.
	if g.largest > 1 {
		for _, w := range g.weights {
			if w/g.largest == 0 {
				return pkg.CommunityResult{}, fmt.Errorf("community weight %g underflows relative to %g", w, g.largest)
			}
		}
	}
	result, err := g.partition(ctx, nodes, opts)
	if err != nil {
		return pkg.CommunityResult{}, err
	}
	if err := g.summarize(ctx, result.Communities); err != nil {
		return pkg.CommunityResult{}, err
	}
	return result, nil
}

// Both discovery and contraction deduplicate original pairs before grouping.
// The caller supplies sorted, unique node IDs.
func project(ctx context.Context, nodes []string, links []pkg.CommunityLink) (projection, error) {
	index := make(map[string]int, len(nodes))
	for i, id := range nodes {
		index[id] = i
	}
	g := projection{index: index, adj: make([][]graph.NodeID, len(nodes)), weights: make(map[linkPair]float64)}
	for _, e := range links {
		if err := ctx.Err(); err != nil {
			return projection{}, err
		}
		a, ok := index[e.Source]
		b, found := index[e.Target]
		if !ok || !found || a == b {
			continue
		}
		w := e.EffectiveWeight()
		if !(w > 0) || math.IsInf(w, 0) {
			return projection{}, fmt.Errorf("invalid community link %q-%q: weight %g, confidence %q", e.Source, e.Target, e.Weight, e.Confidence)
		}
		g.largest = max(w, g.largest)
		pair := linkAt(a, graph.NodeID(b))
		if prev, exists := g.weights[pair]; exists {
			g.weights[pair] = max(w, prev)
			continue
		}
		g.weights[pair] = w
		g.adj[a] = append(g.adj[a], graph.NodeID(b))
		g.adj[b] = append(g.adj[b], graph.NodeID(a))
	}
	for _, row := range g.adj {
		slices.Sort(row)
	}
	return g, nil
}

func (g projection) partition(ctx context.Context, nodes []string, opts pkg.CommunityOptions) (pkg.CommunityResult, error) {
	switch algorithm := opts.Algorithm.(type) {
	case nil, pkg.Leiden:
	case *pkg.Leiden:
		if algorithm == nil {
			return pkg.CommunityResult{}, fmt.Errorf("nil Leiden algorithm")
		}
	case pkg.LinkCommunities:
		return linkCommunities(ctx, nodes, g, algorithm, opts.Policy)
	case *pkg.LinkCommunities:
		if algorithm == nil {
			return pkg.CommunityResult{}, fmt.Errorf("nil LinkCommunities algorithm")
		}
		return linkCommunities(ctx, nodes, g, *algorithm, opts.Policy)
	default:
		return pkg.CommunityResult{}, fmt.Errorf("unsupported community algorithm %T", algorithm)
	}

	labels, err := leidenLabels(ctx, g)
	if err != nil {
		return pkg.CommunityResult{}, err
	}
	return vertexCommunities(ctx, nodes, g, labels, opts.Policy)
}

type projection struct {
	index   map[string]int
	adj     [][]graph.NodeID
	weights map[linkPair]float64
	largest float64
}

type linkPair struct{ a, b int }

func linkAt(i int, j graph.NodeID) linkPair {
	return linkPair{min(i, int(j)), max(i, int(j))}
}

func (g projection) weight(i int, j graph.NodeID) float64 {
	return g.weights[linkAt(i, j)]
}

func (g projection) relativeWeight(i int, j graph.NodeID) float64 {
	return g.weight(i, j) / g.largest
}

// +spec=Measure the subgraph induced by the final members, even if an
// internal link is assigned to another overlapping community.
// +link=component://docs/backend/query.md
func (g projection) summarize(ctx context.Context, groups []pkg.Community) error {
	// Stamp membership once per group without clearing a full bitmap.
	membership := make([]int, len(g.adj))
	for k := range groups {
		c := &groups[k]
		for _, id := range c.Members {
			membership[g.index[id]] = k + 1
		}
		var best float64
		for _, id := range c.Members {
			if err := ctx.Err(); err != nil {
				return err
			}
			i := g.index[id]
			var strength float64
			for _, j := range g.adj[i] {
				w := g.weight(i, j)
				if membership[j] != k+1 {
					c.BoundaryEdges++
					c.BoundaryWeight += w
					continue
				}
				strength += w
				if i < int(j) {
					c.InternalEdges++
					c.InternalWeight += w
				}
			}
			// Members are sorted, so the first maximum wins ties.
			if strength > best {
				best, c.Representative = strength, id
			}
		}
		if math.IsInf(c.InternalWeight, 1) || math.IsInf(c.BoundaryWeight, 1) {
			return fmt.Errorf("community containing %q: weight sum overflows float64", c.Members[0])
		}
	}
	return ctx.Err()
}
