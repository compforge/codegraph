// Package gonum adapts CodeGraph views to Gonum's graph algorithms.
package gonum

import (
	"iter"

	cg "github.com/compforge/codegraph/pkg/graph"
	"gonum.org/v1/gonum/graph"
	"gonum.org/v1/gonum/graph/iterator"
	"gonum.org/v1/gonum/graph/simple"
)

// Dense describes the keys [0,n) of an existing slice. No ID table is needed.
type Dense int

func (n Dense) Contains(id int64) bool { return id >= 0 && id < int64(n) }

func (n Dense) Node(id int64) graph.Node {
	if !n.Contains(id) {
		return nil
	}
	return simple.Node(id)
}

func (n Dense) Nodes() graph.Nodes {
	return iterator.NewImplicitNodes(0, int(n), func(i int) graph.Node { return simple.Node(i) })
}

// Directed is a topology-only view over a graph with dense integer keys.
// Parallel edges remain distinct in the source but share one neighbor here.
type Directed[E cg.Endpoints[int]] struct {
	Dense
	View cg.Graph[int, E]
}

func (g Directed[E]) From(id int64) graph.Nodes {
	if !g.Contains(id) {
		return graph.Empty
	}
	return neighbors(g.View.Outgoing(int(id)), E.TargetKey)
}

func (g Directed[E]) To(id int64) graph.Nodes {
	if !g.Contains(id) {
		return graph.Empty
	}
	return neighbors(g.View.Incoming(int(id)), E.SourceKey)
}

// Gonum iterators can reset and report the number of remaining neighbors.
// Keep only the current row, in first encounter order.
func neighbors[E any](edges iter.Seq[E], endpoint func(E) int) graph.Nodes {
	seen := make(map[int]bool)
	var nodes []graph.Node
	for e := range edges {
		id := endpoint(e)
		if !seen[id] {
			seen[id] = true
			nodes = append(nodes, simple.Node(id))
		}
	}
	return iterator.NewOrderedNodes(nodes)
}

func (g Directed[E]) HasEdgeFromTo(from, to int64) bool {
	if !g.Contains(from) || !g.Contains(to) {
		return false
	}
	for edge := range g.View.Outgoing(int(from)) {
		if edge.TargetKey() == int(to) {
			return true
		}
	}
	return false
}

func (g Directed[E]) HasEdgeBetween(x, y int64) bool {
	return g.HasEdgeFromTo(x, y) || g.HasEdgeFromTo(y, x)
}

func (g Directed[E]) Edge(from, to int64) graph.Edge {
	if !g.HasEdgeFromTo(from, to) {
		return nil
	}
	return simple.Edge{F: simple.Node(from), T: simple.Node(to)}
}
