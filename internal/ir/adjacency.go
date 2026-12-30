package ir

import (
	"context"
	"fmt"
	"iter"

	"github.com/compforge/codegraph/pkg/graph"
	"github.com/compforge/codegraph/pkg/resource"
)

// ProjectedEdge uses node numbers local to a projection. EdgeID refers to
// the original EmitIndex edge, even when the projection changes its source.
type ProjectedEdge struct {
	From, To int
	EdgeID   int
}

func (e ProjectedEdge) SourceKey() int { return e.From }
func (e ProjectedEdge) TargetKey() int { return e.To }

// Adjacency borrows a fixed projection of semantic edges. Single queries can
// scan it directly. Analyze prepares both directions for repeated traversal.
type Adjacency struct {
	nodes              int
	edges              []ProjectedEdge
	offsets, positions []int
}

var (
	_ graph.Graph[int, ProjectedEdge] = (*Adjacency)(nil)
	_ graph.Edge[int]                 = ProjectedEdge{}
	_ resource.Analyzer               = (*Adjacency)(nil)
	_ resource.Resource               = (*Adjacency)(nil)
)

func NewAdjacency(nodes int, edges []ProjectedEdge) *Adjacency {
	return &Adjacency{nodes: nodes, edges: edges}
}

func (a *Adjacency) Nodes() iter.Seq[int] {
	return func(yield func(int) bool) {
		for node := range a.nodes {
			if !yield(node) {
				return
			}
		}
	}
}

func (a *Adjacency) Outgoing(node int) iter.Seq[ProjectedEdge] { return a.incident(node, false) }
func (a *Adjacency) Incoming(node int) iter.Seq[ProjectedEdge] { return a.incident(node, true) }

func (a *Adjacency) incident(node int, incoming bool) iter.Seq[ProjectedEdge] {
	return func(yield func(ProjectedEdge) bool) {
		if node < 0 || node >= a.nodes {
			return
		}
		if a.offsets == nil {
			for _, e := range a.edges {
				endpoint := e.From
				if incoming {
					endpoint = e.To
				}
				if endpoint == node && !yield(e) {
					return
				}
			}
			return
		}
		row := node
		if incoming {
			row += a.nodes
		}
		for _, pos := range a.positions[a.offsets[row]:a.offsets[row+1]] {
			if !yield(a.edges[pos]) {
				return
			}
		}
	}
}

// +spec=Both directions retain every projected edge in input order. Only
// positions are indexed, so parallel sites keep their own original evidence.
// +link=component://docs/resource.md#图视图与邻接索引
func (a *Adjacency) Analyze(ctx context.Context) error {
	if err := ctx.Err(); err != nil || a.offsets != nil {
		return err
	}
	// Outgoing rows precede incoming rows in one contiguous buffer.
	offsets := make([]int, 2*a.nodes+1)
	for _, e := range a.edges {
		if err := ctx.Err(); err != nil {
			return err
		}
		if e.From < 0 || e.From >= a.nodes || e.To < 0 || e.To >= a.nodes {
			return fmt.Errorf("semantic edge %d projects to %d -> %d outside %d nodes", e.EdgeID, e.From, e.To, a.nodes)
		}
		offsets[e.From]++
		offsets[a.nodes+e.To]++
	}
	for i := 1; i < len(offsets); i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		offsets[i] += offsets[i-1]
	}
	positions := make([]int, len(a.edges)*2)
	// Reverse fill turns each end offset into its row's start.
	for i := len(a.edges) - 1; i >= 0; i-- {
		if err := ctx.Err(); err != nil {
			return err
		}
		e := a.edges[i]
		offsets[e.From]--
		positions[offsets[e.From]] = i
		offsets[a.nodes+e.To]--
		positions[offsets[a.nodes+e.To]] = i
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	a.offsets, a.positions = offsets, positions
	return nil
}

func (a *Adjacency) Release() { a.offsets, a.positions = nil, nil }
