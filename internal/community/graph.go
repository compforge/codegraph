package community

import (
	"iter"

	"github.com/compforge/codegraph/pkg/graph"
)

// A projected link is undirected. Each walk orients it relative to the
// requested endpoint, preserving the effective weight in the caller's units.
type weightedEdge struct {
	from, to int
	weight   float64
}

func (e weightedEdge) SourceKey() int { return e.from }
func (e weightedEdge) TargetKey() int { return e.to }

var (
	_ graph.Graph[int, weightedEdge] = projection{}
	_ graph.Edge[int]                = weightedEdge{}
)

func (g projection) Nodes() iter.Seq[int] {
	return func(yield func(int) bool) {
		for i := range g.adj {
			if !yield(i) {
				return
			}
		}
	}
}

func (g projection) Outgoing(from int) iter.Seq[weightedEdge] {
	return func(yield func(weightedEdge) bool) {
		if from < 0 || from >= len(g.adj) {
			return
		}
		for _, to := range g.adj[from] {
			if !yield(weightedEdge{from, to, g.weight(from, to)}) {
				return
			}
		}
	}
}

func (g projection) Incoming(to int) iter.Seq[weightedEdge] {
	return func(yield func(weightedEdge) bool) {
		for edge := range g.Outgoing(to) {
			if !yield(weightedEdge{edge.to, edge.from, edge.weight}) {
				return
			}
		}
	}
}
