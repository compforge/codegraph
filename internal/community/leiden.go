package community

import (
	"context"
	"math/rand/v2"

	"github.com/compforge/codegraph/pkg"
	"gonum.org/v1/gonum/graph"
	"gonum.org/v1/gonum/graph/community"
	"gonum.org/v1/gonum/graph/iterator"
	"gonum.org/v1/gonum/graph/simple"
)

// leidenView borrows the sorted projection for one synchronous partition.
// Node IDs are positions in the sorted input, never public graph IDs.
type leidenView struct {
	projection
	ctx context.Context
}

var _ graph.WeightedUndirected = leidenView{}

func (g leidenView) Node(id int64) graph.Node {
	if id < 0 || id >= int64(len(g.adj)) {
		return nil
	}
	return simple.Node(id)
}

func (g leidenView) Nodes() graph.Nodes {
	return iterator.NewImplicitNodes(0, len(g.adj), func(i int) graph.Node { return simple.Node(i) })
}

func (g leidenView) From(id int64) graph.Nodes {
	checkLeiden(g.ctx)
	if id < 0 || id >= int64(len(g.adj)) {
		return graph.Empty
	}
	row := g.adj[id]
	return iterator.NewImplicitNodes(0, len(row), func(i int) graph.Node { return simple.Node(row[i]) })
}

func (g leidenView) Weight(x, y int64) (float64, bool) {
	if x < 0 || y < 0 || x >= int64(len(g.adj)) || y >= int64(len(g.adj)) {
		return 0, false
	}
	if x == y {
		return 0, true
	}
	w, ok := g.weights[linkAt(int(x), int(y))]
	if !ok {
		return 0, false
	}
	return w / g.largest, true
}

func (g leidenView) HasEdgeBetween(x, y int64) bool {
	_, ok := g.Weight(x, y)
	return x != y && ok
}

func (g leidenView) Edge(x, y int64) graph.Edge                        { return g.WeightedEdge(x, y) }
func (g leidenView) EdgeBetween(x, y int64) graph.Edge                 { return g.WeightedEdge(x, y) }
func (g leidenView) WeightedEdgeBetween(x, y int64) graph.WeightedEdge { return g.WeightedEdge(x, y) }

func (g leidenView) WeightedEdge(x, y int64) graph.WeightedEdge {
	w, ok := g.Weight(x, y)
	if !ok || x == y {
		return nil
	}
	return simple.WeightedEdge{F: simple.Node(x), T: simple.Node(y), W: w}
}

// +why=Gonum has no error return from adjacency reads or the shuffles in
// its local moving phase. Unwind only our private cancellation signal so
// a canceled request leaves no solver running in the background.
type leidenCanceled struct{ err error }

func checkLeiden(ctx context.Context) {
	if err := ctx.Err(); err != nil {
		panic(leidenCanceled{err})
	}
}

type leidenSource struct {
	ctx context.Context
	rng *rand.PCG
}

func (s leidenSource) Uint64() uint64 {
	checkLeiden(s.ctx)
	return s.rng.Uint64()
}

// +spec=The same weighted projection has a reproducible partition regardless
// of input order. Only the solver sees normalized weights.
// +link=component://docs/backend/query.md
func leidenLabels(ctx context.Context, g projection) (labels []int, err error) {
	defer func() {
		if r := recover(); r != nil {
			if canceled, ok := r.(leidenCanceled); ok {
				labels, err = nil, canceled.err
				return
			}
			panic(r)
		}
	}()
	labels = make([]int, len(g.adj))
	if len(g.weights) == 0 {
		for i := range labels {
			labels[i] = i
		}
		return labels, ctx.Err()
	}
	source := leidenSource{ctx, rand.NewPCG(1, 2)}
	partition := community.Leiden(leidenView{g, ctx}, 1, source)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for label, group := range partition.Communities() {
		for _, node := range group {
			labels[node.ID()] = label
		}
	}
	return labels, ctx.Err()
}

// +spec=A refinement must reduce net connectivity cost, preserve source connectivity and never increase the weight of cut links. Nets do not create links.
// +link=component://docs/backend/query.md
func vertexCommunities(ctx context.Context, nodes []string, g projection, labels []int, policy pkg.CommunityPolicy) (pkg.CommunityResult, error) {
	var result pkg.CommunityResult
	if len(policy.Nets) > 0 {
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
