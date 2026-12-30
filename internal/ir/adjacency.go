package ir

import (
	"context"
	"fmt"
	"iter"

	"github.com/compforge/codegraph/pkg/graph"
	"github.com/compforge/codegraph/pkg/resource"
)

// ProjectedEdge uses node numbers local to a projection. EdgeID refers to
// the original semantic edge, even when the projection changes its source.
type ProjectedEdge struct {
	From, To int
	EdgeID   int
}

func (e ProjectedEdge) SourceKey() int { return e.From }
func (e ProjectedEdge) TargetKey() int { return e.To }

// Adjacency borrows a fixed projection of semantic edges. Single queries can
// scan it directly. Analyze prepares both directions for repeated traversal.
type Adjacency struct {
	nodes   int
	edges   []ProjectedEdge
	out, in adjacencyRows
}

type adjacencyRows struct {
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
		rows := a.out
		if incoming {
			rows = a.in
		}
		if rows.offsets == nil {
			for _, e := range a.edges {
				if e.endpoint(incoming) == node && !yield(e) {
					return
				}
			}
			return
		}
		for _, pos := range rows.positions[rows.offsets[node]:rows.offsets[node+1]] {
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
	// Publish both directions together, even when cancellation interrupts the second.
	out, err := a.indexRows(ctx, false)
	if err != nil {
		return err
	}
	in, err := a.indexRows(ctx, true)
	if err != nil {
		return err
	}
	a.out, a.in = out, in
	return nil
}

func (a *Adjacency) analyzeOutgoing(ctx context.Context) error {
	out, err := a.indexRows(ctx, false)
	if err == nil {
		a.out = out
	}
	return err
}

func (a *Adjacency) indexRows(ctx context.Context, incoming bool) (adjacencyRows, error) {
	rows := a.out
	if incoming {
		rows = a.in
	}
	if err := ctx.Err(); err != nil || rows.offsets != nil {
		return rows, err
	}
	storage := make([]int, a.nodes+1+len(a.edges))
	offsets, positions := storage[:a.nodes+1], storage[a.nodes+1:]
	for _, e := range a.edges {
		if err := ctx.Err(); err != nil {
			return adjacencyRows{}, err
		}
		if e.From < 0 || e.From >= a.nodes || e.To < 0 || e.To >= a.nodes {
			return adjacencyRows{}, fmt.Errorf("semantic edge %d projects to %d -> %d outside %d nodes", e.EdgeID, e.From, e.To, a.nodes)
		}
		offsets[e.endpoint(incoming)]++
	}
	for i := 1; i < len(offsets); i++ {
		if err := ctx.Err(); err != nil {
			return adjacencyRows{}, err
		}
		offsets[i] += offsets[i-1]
	}
	// Reverse fill turns each end offset into its row's start.
	for i := len(a.edges) - 1; i >= 0; i-- {
		if err := ctx.Err(); err != nil {
			return adjacencyRows{}, err
		}
		node := a.edges[i].endpoint(incoming)
		offsets[node]--
		positions[offsets[node]] = i
	}
	return adjacencyRows{offsets, positions}, ctx.Err()
}

func (e ProjectedEdge) endpoint(incoming bool) int {
	if incoming {
		return e.To
	}
	return e.From
}

func (a *Adjacency) Release() { a.out, a.in = adjacencyRows{}, adjacencyRows{} }
