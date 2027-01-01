package flow

import (
	"context"
	"iter"
	"slices"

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
	active := make([]bool, len(blocks))
	var work fixpoint.Worklist[int]
	start := func(i int) {
		tasks[i].State = first + i
		work.Schedule(&tasks[i])
	}
	schedule := func(at int) {
		if i := at - first; i >= 0 && i < len(blocks) && active[i] {
			work.Schedule(&tasks[i])
		}
	}
	run := func(t *fixpoint.Task[int]) error { return visit(t.State, schedule) }
	if hasSpanningCycle(blocks, first) {
		for i := range blocks {
			active[i] = true
			start(i)
		}
		return work.Solve(ctx, run)
	}
	region := blockRegion{blocks: blocks, first: first}
	groups, err := search.TopologicalComponents(ctx, region, nil)
	if err != nil {
		return err
	}
	region.active = active
	for _, group := range groups {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !group.Cyclic {
			if err := visit(first+group.Nodes[0], nil); err != nil {
				return err
			}
			continue
		}
		for _, i := range group.Nodes {
			active[i] = true
		}
		order := group.Nodes
		// +spec=Restrict reverse postorder and rescheduling to the current SCC.
		// +link=component://docs/compiler/analysis.md#数据流求解
		// Tarjan pops the DFS root last. With at most two blocks the root
		// determines the entire reverse postorder.
		if len(order) <= 2 {
			slices.Reverse(order)
		} else {
			order, err = search.ReversePostorderFrom(ctx, region, order[len(order)-1])
			if err != nil {
				return err
			}
		}
		for _, i := range order {
			start(i)
		}
		if err := work.Solve(ctx, run); err != nil {
			return err
		}
		for _, i := range group.Nodes {
			active[i] = false
		}
	}
	return ctx.Err()
}

// blockRegion reads the original CFG with region-local indices. An optional
// membership mask restricts the view to one component during traversal.
type blockRegion struct {
	blocks []ir.BasicBlock
	first  int
	active []bool
}

func (g blockRegion) contains(i int) bool {
	return i >= 0 && i < len(g.blocks) && (g.active == nil || g.active[i])
}

func (g blockRegion) Nodes() iter.Seq[int] {
	return func(yield func(int) bool) {
		for i := range g.blocks {
			if g.contains(i) && !yield(i) {
				return
			}
		}
	}
}

type blockEdge struct{ from, to int }

func (e blockEdge) Source() int { return e.from }
func (e blockEdge) Target() int { return e.to }

func (g blockRegion) Outgoing(i int) iter.Seq[blockEdge] {
	return func(yield func(blockEdge) bool) {
		if !g.contains(i) {
			return
		}
		for _, edge := range g.blocks[i].Successors {
			if to := edge.To - g.first; g.contains(to) && !yield(blockEdge{i, to}) {
				return
			}
		}
	}
}
