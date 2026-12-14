package graphstore

import (
	"context"
	"fmt"
	"slices"

	"github.com/FlavioCFOliveira/GoGraph/graph"
	"github.com/FlavioCFOliveira/GoGraph/graph/csr"
	"github.com/FlavioCFOliveira/GoGraph/search/community"
	"github.com/compforge/codegraph/pkg"
)

// Communities projects selected IDs onto a sorted, simple undirected graph.
// Only the vertex partitioner needs a CSR or a single label per node.
func Communities(ctx context.Context, ids []string, links []pkg.CommunityLink, opts pkg.CommunityOptions) (pkg.CommunityResult, error) {
	if err := ctx.Err(); err != nil {
		return pkg.CommunityResult{}, err
	}
	if opts.Policy.MaxMemberships < 0 {
		return pkg.CommunityResult{}, fmt.Errorf("MaxMemberships must be non-negative")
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
			return pkg.CommunityResult{}, err
		}
		a, ok := index[e.Source]
		b, found := index[e.Target]
		if !ok || !found || a == b {
			continue
		}
		adj[a] = append(adj[a], graph.NodeID(b))
		adj[b] = append(adj[b], graph.NodeID(a))
	}
	for i, row := range adj {
		slices.Sort(row)
		adj[i] = slices.Compact(row)
	}
	switch algorithm := opts.Algorithm.(type) {
	case nil, pkg.Leiden:
	case *pkg.Leiden:
		if algorithm == nil {
			return pkg.CommunityResult{}, fmt.Errorf("nil Leiden algorithm")
		}
	case pkg.LinkCommunities:
		return linkCommunities(ctx, nodes, adj, algorithm, opts.Policy)
	case *pkg.LinkCommunities:
		if algorithm == nil {
			return pkg.CommunityResult{}, fmt.Errorf("nil LinkCommunities algorithm")
		}
		return linkCommunities(ctx, nodes, adj, *algorithm, opts.Policy)
	default:
		return pkg.CommunityResult{}, fmt.Errorf("unsupported community algorithm %T", algorithm)
	}

	labels, err := leidenLabels(ctx, adj)
	if err != nil {
		return pkg.CommunityResult{}, err
	}
	return vertexCommunities(ctx, nodes, index, adj, labels, opts.Policy)
}

func leidenLabels(ctx context.Context, adj [][]graph.NodeID) ([]int, error) {
	offsets := make([]uint64, len(adj)+1)
	var edges []graph.NodeID
	for i, row := range adj {
		edges = append(edges, row...)
		offsets[i+1] = uint64(len(edges))
	}
	if len(edges) == 0 {
		return nil, nil
	}
	g := csr.FromArrays[float64](offsets, edges, nil, uint64(len(adj)), uint64(len(edges)))
	p, err := community.LeidenCtx(ctx, g, community.DefaultLeidenOptions())
	if err != nil {
		return nil, err
	}
	return p.Community, nil
}

// +spec=A refinement must reduce net connectivity cost, preserve source connectivity and never increase the number of cut links. Nets do not create links.
// +link=component://docs/query.md
func vertexCommunities(ctx context.Context, nodes []string, index map[string]int, adj [][]graph.NodeID, labels []int, policy pkg.CommunityPolicy) (pkg.CommunityResult, error) {
	var result pkg.CommunityResult
	if len(policy.Nets) > 0 {
		if len(labels) == 0 {
			labels = make([]int, len(nodes))
		}
		// Isolates need distinct labels when measuring net connectivity.
		for i, row := range adj {
			if len(row) == 0 {
				labels[i] = -1 - i
			}
		}
		before, after, err := refineCommunities(ctx, nodes, index, adj, labels, policy)
		if err != nil {
			return pkg.CommunityResult{}, err
		}
		result.InitialConnectivityCost, result.ConnectivityCost = before, after
	}
	// GoGraph gives all zero-degree slots the same sentinel. Each real isolate
	// must survive as its own member, even for an entirely edgeless projection.
	var out []pkg.Community
	groups := map[int]int{}
	best := map[int]int{}
	for i, id := range nodes {
		if err := ctx.Err(); err != nil {
			return pkg.CommunityResult{}, err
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
	result.Communities = out
	return result, nil
}
