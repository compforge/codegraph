// Package community discovers vertex partitions and overlapping link communities
// from selected IDs and relation endpoints.
package community

import (
	"context"
	"fmt"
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
