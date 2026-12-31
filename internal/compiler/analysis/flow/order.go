package flow

import (
	"context"
	"slices"

	"github.com/FlavioCFOliveira/GoGraph/graph"
	"github.com/FlavioCFOliveira/GoGraph/graph/csr"
	"github.com/FlavioCFOliveira/GoGraph/search"
	"github.com/compforge/codegraph/internal/compiler/analysis/fixpoint"
	"github.com/compforge/codegraph/internal/ir"
)

// A nil schedule means all successors already have a later turn.
type blockVisit func(at int, schedule func(int)) error

// +spec=Only the range spanned by edges to earlier blocks or self can
// contain cycles. Its prefix and suffix are already in topological order.
// +link=component://docs/compiler/analysis.md#数据流求解
func solveBlocks(ctx context.Context, blocks []ir.BasicBlock, visit blockVisit) error {
	first, end := len(blocks), 0
	for i := range blocks {
		if err := ctx.Err(); err != nil {
			return err
		}
		for _, e := range blocks[i].Successors {
			if e.To <= i {
				first, end = min(first, e.To), i+1
			}
		}
	}
	for i := 0; i < len(blocks); {
		if err := ctx.Err(); err != nil {
			return err
		}
		if i == first {
			if err := solveRegion(ctx, blocks[first:end], first, visit); err != nil {
				return err
			}
			i = end
			continue
		}
		if err := visit(i, nil); err != nil {
			return err
		}
		i++
	}
	return ctx.Err()
}

// An edge to each next block and one from the last to the first prove
// that the whole region is one SCC, even if it also has other exits.
func hasSpanningCycle(blocks []ir.BasicBlock, first int) bool {
	for i := range blocks {
		next := first + (i+1)%len(blocks)
		if !slices.ContainsFunc(blocks[i].Successors, func(e ir.FlowEdge) bool { return e.To == next }) {
			return false
		}
	}
	return true
}

// first is the minimum target of all non-forward edges. Every successor
// of this region is in the region or its suffix.
func solveRegion(ctx context.Context, blocks []ir.BasicBlock, first int, visit blockVisit) error {
	tasks := make([]fixpoint.Task[int], len(blocks))
	started := make([]bool, len(blocks))
	var work fixpoint.Worklist[int]
	start := func(i int) {
		started[i] = true
		tasks[i].State = first + i
		work.Schedule(&tasks[i])
	}
	schedule := func(at int) {
		// An earlier component cannot be a successor in topological order.
		// Later components will read the merged inputs on their first visit.
		if i := at - first; i < len(blocks) && started[i] {
			work.Schedule(&tasks[i])
		}
	}
	run := func(t *fixpoint.Task[int]) error { return visit(t.State, schedule) }
	if hasSpanningCycle(blocks, first) {
		for i := range blocks {
			start(i)
		}
		return work.Solve(ctx, run)
	}
	groups, err := flowComponents(ctx, blocks, first)
	if err != nil {
		return err
	}
	// GoGraph v0.19 emits Tarjan components in sink-first order.
	for _, group := range slices.Backward(groups) {
		for _, n := range slices.Backward(group) {
			start(int(n))
		}
		if err := work.Solve(ctx, run); err != nil {
			return err
		}
	}
	// Tarjan omits isolated vertices. They may still receive prefix inputs
	// or feed the suffix through edges outside the projection.
	for i := range blocks {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !started[i] {
			if err := visit(first+i, nil); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}

func flowComponents(ctx context.Context, blocks []ir.BasicBlock, first int) ([][]graph.NodeID, error) {
	offsets := make([]uint64, len(blocks)+1)
	edges := make([]graph.NodeID, 0, len(blocks))
	for i := range blocks {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// Reverse DFS successor order so independent branches usually
		// return to source order when we reverse the component order.
		for _, e := range slices.Backward(blocks[i].Successors) {
			if to := e.To - first; to < len(blocks) {
				edges = append(edges, graph.NodeID(to))
			}
		}
		offsets[i+1] = uint64(len(edges))
	}
	cfg := csr.FromArrays[struct{}](offsets, edges, nil, uint64(len(blocks)), uint64(len(edges)))
	return search.TarjanSCCCtx(ctx, cfg)
}
