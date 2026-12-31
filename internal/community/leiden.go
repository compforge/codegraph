package community

import (
	"context"

	"github.com/FlavioCFOliveira/GoGraph/graph"
	"github.com/FlavioCFOliveira/GoGraph/graph/csr"
	"github.com/FlavioCFOliveira/GoGraph/search/community"
	"github.com/compforge/codegraph/pkg"
)

// +spec=Each undirected pair contributes one arc in each direction.
// Effective weights stay in the projection for refinement and summaries.
// +link=component://docs/backend/query.md#从选定关系发现社区
func leidenLabels(ctx context.Context, g projection) ([]int, error) {
	offsets := make([]uint64, len(g.adj)+1)
	edges := make([]graph.NodeID, 0, 2*len(g.weights))
	for i, row := range g.adj {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for _, j := range row {
			edges = append(edges, graph.NodeID(j))
		}
		offsets[i+1] = uint64(len(edges))
	}
	topology := csr.FromArrays[float64](offsets, edges, nil, uint64(len(g.adj)), uint64(len(edges)))
	partition, err := community.LeidenCtx(ctx, topology, community.DefaultLeidenOptions())
	if err != nil {
		return nil, err
	}
	// GoGraph marks isolated vertices as unused CSR slots. Every input
	// ID in this dense projection represents a real vertex.
	next := partition.NumCommunities
	for i, label := range partition.Community {
		if label < 0 {
			partition.Community[i] = next
			next++
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return partition.Community, nil
}

// +spec=A refinement must reduce net connectivity cost, preserve source connectivity and never increase the weight of cut links. Nets do not create links.
// +link=component://docs/backend/query.md
func vertexCommunities(ctx context.Context, nodes []string, g projection, labels []int, policy pkg.CommunityPolicy) (pkg.CommunityResult, error) {
	var result pkg.CommunityResult
	if len(policy.Nets) > 0 {
		if err := g.validateRelativeWeights(); err != nil {
			return pkg.CommunityResult{}, err
		}
		before, after, err := refineCommunities(ctx, nodes, g.index, g, labels, policy)
		if err != nil {
			return pkg.CommunityResult{}, err
		}
		result.InitialConnectivityCost, result.ConnectivityCost = before, after
	}
	var out []pkg.Community
	groups := map[int]int{}
	for i, id := range nodes {
		if err := ctx.Err(); err != nil {
			return pkg.CommunityResult{}, err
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
	}
	result.Communities = out
	return result, nil
}
