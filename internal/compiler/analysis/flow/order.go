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

// If the first successors trace a cycle through the entire region,
// block order is already reverse postorder for this single SCC.
func hasSpanningCycle(blocks []ir.BasicBlock, first int) bool {
	for i := range blocks {
		next := first + (i+1)%len(blocks)
		if succ := blocks[i].Successors; len(succ) == 0 || succ[0].To != next {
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
	for _, group := range groups {
		for _, n := range group {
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
	offsets := make([]uint64, len(blocks)+1, len(blocks)+2)
	edges := make([]graph.NodeID, 0, len(blocks))
	for i := range blocks {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for _, e := range blocks[i].Successors {
			if to := e.To - first; to < len(blocks) {
				edges = append(edges, graph.NodeID(to))
			}
		}
		offsets[i+1] = uint64(len(edges))
	}
	cfg := csr.FromArrays[struct{}](offsets, edges, nil, uint64(len(blocks)), uint64(len(edges)))
	groups, err := search.TarjanSCCCtx(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(groups, func(g []graph.NodeID) bool { return len(g) > 1 }) {
		slices.Reverse(groups)
		return groups, nil
	}

	// +spec=Visit SCC roots sink-first. Every edge leaving the current SCC
	// then reaches a finished vertex, so its members stay contiguous in RPO.
	// +link=component://docs/compiler/analysis.md#数据流求解
	root := graph.NodeID(len(blocks))
	for _, group := range groups {
		// GoGraph emits each Tarjan root last in its component.
		edges = append(edges, group[len(group)-1])
	}
	offsets = append(offsets, uint64(len(edges)))
	rooted := csr.FromArrays[struct{}](offsets, edges, nil, uint64(len(blocks)+1), uint64(len(edges)))
	order, err := search.ReversePostorderCtx(ctx, rooted, root)
	if err != nil {
		return nil, err
	}
	order = order[1:] // Skip the synthetic root.
	slices.Reverse(groups)
	for i, group := range groups {
		n := len(group)
		groups[i], order = order[:n:n], order[n:]
	}
	return groups, nil
}
