package graphstore

import (
	"context"
	"slices"

	"github.com/FlavioCFOliveira/GoGraph/graph"
	"github.com/FlavioCFOliveira/GoGraph/graph/csr"
	"github.com/FlavioCFOliveira/GoGraph/search/community"
	"github.com/compforge/codegraph/pkg"
)

// Communities gives the engine dense IDs and sorted, symmetric adjacency.
// Both affect tie breaking, so input order must not leak into the CSR.
func Communities(ctx context.Context, ids []string, links []pkg.CommunityLink) ([]pkg.Community, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	nodes := slices.Clone(ids)
	slices.Sort(nodes)
	nodes = slices.Compact(nodes)
	index := make(map[string]int, len(nodes))
	for i, id := range nodes {
		index[id] = i
	}
	adj := make([][]graph.NodeID, len(nodes))
	for _, e := range links {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		a, ok := index[e.Source]
		b, found := index[e.Target]
		if !ok || !found || a == b {
			continue
		}
		adj[a] = append(adj[a], graph.NodeID(b))
		adj[b] = append(adj[b], graph.NodeID(a))
	}
	offsets := make([]uint64, len(nodes)+1)
	var edges []graph.NodeID
	for i, row := range adj {
		slices.Sort(row)
		adj[i] = slices.Compact(row)
		edges = append(edges, adj[i]...)
		offsets[i+1] = uint64(len(edges))
	}
	var labels []int
	if len(edges) > 0 {
		g := csr.FromArrays[float64](offsets, edges, nil, uint64(len(nodes)), uint64(len(edges)))
		p, err := community.LeidenCtx(ctx, g, community.DefaultLeidenOptions())
		if err != nil {
			return nil, err
		}
		labels = p.Community
	}
	// GoGraph gives all zero-degree slots the same sentinel. Each real isolate
	// must survive as its own member, even for an entirely edgeless projection.
	var out []pkg.Community
	groups := map[int]int{}
	best := map[int]int{}
	for i, id := range nodes {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(adj[i]) == 0 {
			out = append(out, pkg.Community{Members: []string{id}})
			continue
		}
		label := labels[i]
		pos, ok := groups[label]
		if !ok {
			pos = len(out)
			groups[label] = pos
			out = append(out, pkg.Community{})
		}
		c := &out[pos]
		c.Members = append(c.Members, id)
		degree := 0
		for _, j := range adj[i] {
			if labels[j] != label {
				c.BoundaryEdges++
				continue
			}
			degree++
			if i < int(j) {
				c.InternalEdges++
			}
		}
		if degree > best[label] {
			best[label] = degree
			c.Representative = id
		}
	}
	return out, nil
}
