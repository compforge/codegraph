package community

import (
	"context"
	"fmt"
	"math"

	"github.com/FlavioCFOliveira/GoGraph/graph"
	"github.com/FlavioCFOliveira/GoGraph/graph/csr"
	leiden "github.com/FlavioCFOliveira/GoGraph/search/community"
	"github.com/compforge/codegraph/pkg"
)

func leidenLabels(ctx context.Context, projected projection) ([]int, error) {
	adj := projected.adj
	copies, err := projected.arcScale(ctx)
	if err != nil {
		return nil, err
	}
	offsets := make([]uint64, len(adj)+1)
	edges := make([]graph.NodeID, 0, 2*len(projected.weights))
	for i, row := range adj {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if copies == 1 {
			edges = append(edges, row...)
		} else {
			for _, j := range row {
				n := int(math.Round(projected.relativeWeight(i, j) * float64(copies)))
				for range n {
					edges = append(edges, j)
				}
			}
		}
		offsets[i+1] = uint64(len(edges))
	}
	if len(edges) == 0 {
		return nil, nil
	}
	g := csr.FromArrays[float64](offsets, edges, nil, uint64(len(adj)), uint64(len(edges)))
	p, err := leiden.LeidenCtx(ctx, g, leiden.DefaultLeidenOptions())
	if err != nil {
		return nil, err
	}
	return p.Community, nil
}

// +tmp=GoGraph ignores CSR weights until FlavioCFOliveira/GoGraph#38 lands.
// Replace parallel arcs with WeightedLeidenCtx when available. Use the
// smallest exact integer ratio when possible and bound CSR expansion.
func (g projection) arcScale(ctx context.Context) (int, error) {
	const maxCopies = 256
	for copies := 1; copies <= maxCopies; copies++ {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		exact := true
		for _, w := range g.weights {
			x := w / g.largest * float64(copies)
			if x < 0.5 || math.Abs(x-math.Round(x)) > 1e-14*x {
				exact = false
				break
			}
		}
		if exact {
			return copies, nil
		}
	}
	return 0, fmt.Errorf("Leiden requires effective weights proportional to integers in [1, %d] with this GoGraph version", maxCopies)
}

// +spec=A refinement must reduce net connectivity cost, preserve source connectivity and never increase the weight of cut links. Nets do not create links.
// +link=component://docs/query.md
func vertexCommunities(ctx context.Context, nodes []string, index map[string]int, g projection, labels []int, policy pkg.CommunityPolicy) (pkg.CommunityResult, error) {
	adj := g.adj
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
		before, after, err := refineCommunities(ctx, nodes, index, g, labels, policy)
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
