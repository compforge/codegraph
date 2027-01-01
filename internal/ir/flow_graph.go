package ir

import (
	"context"
	"fmt"
	"iter"

	"github.com/compforge/codegraph/pkg/graph"
	"github.com/compforge/codegraph/pkg/resource"
)

// FlowGraph borrows a fixed set of blocks. Block numbers are local to this
// control flow, including when the file has several independent entries.
type FlowGraph struct {
	blocks    []BasicBlock
	first     int
	offsets   []int
	positions []flowPosition
}

type flowPosition struct{ from, slot int }

// ControlEdge supplies the source that is implicit in BasicBlock.Successors.
type ControlEdge struct {
	From int
	FlowEdge
}

func (e ControlEdge) SourceKey() int { return e.From }
func (e ControlEdge) TargetKey() int { return e.To }

var (
	_ graph.Graph[int, ControlEdge] = (*FlowGraph)(nil)
	_ graph.Endpoints[int]          = ControlEdge{}
	_ resource.Analyzer             = (*FlowGraph)(nil)
	_ resource.Resource             = (*FlowGraph)(nil)
)

func NewFlowGraph(blocks []BasicBlock) *FlowGraph { return &FlowGraph{blocks: blocks} }

// BodyGraph restricts traversal and index construction to one independent
// entry while preserving the original block numbers on both ends of an edge.
func (f *ControlFlow) BodyGraph(i int) *FlowGraph {
	return &FlowGraph{blocks: f.Body(i), first: f.Entries[i]}
}

func (g *FlowGraph) Nodes() iter.Seq[int] {
	return func(yield func(int) bool) {
		for i := range g.blocks {
			if !yield(g.first + i) {
				return
			}
		}
	}
}

func (g *FlowGraph) Outgoing(from int) iter.Seq[ControlEdge] {
	return func(yield func(ControlEdge) bool) {
		if from < g.first || from-g.first >= len(g.blocks) {
			return
		}
		for _, edge := range g.blocks[from-g.first].Successors {
			if !yield(ControlEdge{from, edge}) {
				return
			}
		}
	}
}

// Incoming scans the blocks for one-off reads. Repeated reverse walks can
// prepare the index once with Analyze.
func (g *FlowGraph) Incoming(to int) iter.Seq[ControlEdge] {
	return func(yield func(ControlEdge) bool) {
		if to < g.first || to-g.first >= len(g.blocks) {
			return
		}
		if g.offsets != nil {
			row := to - g.first
			for _, p := range g.positions[g.offsets[row]:g.offsets[row+1]] {
				if !yield(ControlEdge{g.first + p.from, g.blocks[p.from].Successors[p.slot]}) {
					return
				}
			}
			return
		}
		for from := range g.blocks {
			for _, edge := range g.blocks[from].Successors {
				if edge.To == to && !yield(ControlEdge{g.first + from, edge}) {
					return
				}
			}
		}
	}
}

// +spec=Reverse lookup stores only source and successor positions. Releasing
// the index preserves branch order, parallel guards and forward traversal.
// +link=component://docs/resource.md#图视图与邻接索引
func (g *FlowGraph) Analyze(ctx context.Context) error {
	if err := ctx.Err(); err != nil || g.offsets != nil {
		return err
	}
	// Count incoming edges to reserve one flat buffer for the whole CFG.
	offsets := make([]int, len(g.blocks)+1)
	for i := range g.blocks {
		if err := ctx.Err(); err != nil {
			return err
		}
		for _, edge := range g.blocks[i].Successors {
			if edge.To < g.first || edge.To-g.first >= len(g.blocks) {
				return fmt.Errorf("control flow from block %d references unknown block %d", g.first+i, edge.To)
			}
			offsets[edge.To-g.first]++
		}
	}
	for i := 1; i < len(offsets); i++ {
		offsets[i] += offsets[i-1]
	}
	positions := make([]flowPosition, offsets[len(g.blocks)])
	// Fill backwards so each end offset becomes the start of its row.
	// This preserves the same order as the unindexed scan.
	for from := len(g.blocks) - 1; from >= 0; from-- {
		if err := ctx.Err(); err != nil {
			return err
		}
		row := g.blocks[from].Successors
		for slot := len(row) - 1; slot >= 0; slot-- {
			to := row[slot].To - g.first
			offsets[to]--
			positions[offsets[to]] = flowPosition{from, slot}
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	g.offsets, g.positions = offsets, positions
	return nil
}

func (g *FlowGraph) Release() { g.offsets, g.positions = nil, nil }
