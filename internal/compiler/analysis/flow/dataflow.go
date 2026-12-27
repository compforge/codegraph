package flow

import (
	"context"
	"maps"

	"github.com/compforge/codegraph/internal/compiler/analysis/fixpoint"
	"github.com/compforge/codegraph/internal/compiler/ir"
)

// Transfer mutates a private copy of the block input. Join grows a may
// analysis or weakens a must analysis and reports whether the input changed.
type forwardAnalysis[S any] struct {
	transfer func(S, ir.BasicBlock)
	guard    func(S, *ir.Guard, *ir.Graph) error
	join     func(S, S, *ir.Graph) (bool, error)
}

// +spec=Only reachable paths participate in joins. Nil denotes an unreached
// block, while an empty map denotes a reached block without known facts.
// +why=A loop may change a read before a store even when the store leaves
// the same output. Materialize reads from final inputs after convergence.
// +link=component://docs/compiler/README.md#数据流求解
func solveForward[V any, S ~map[ir.FlowVariable]V](ctx context.Context, g *ir.Graph, flow ir.ControlFlow, analysis forwardAnalysis[S]) ([]S, error) {
	inputs := make([]S, len(flow.Blocks))
	var work fixpoint.Worklist[int]
	blocks := make([]fixpoint.Task[int], len(flow.Blocks))
	for i := range blocks {
		blocks[i].State = i
	}
	for _, at := range flow.Entries {
		inputs[at] = make(S)
		work.Schedule(&blocks[at])
	}
	err := work.Solve(ctx, func(task *fixpoint.Task[int]) error {
		at := task.State
		block := flow.Blocks[at]
		if err := g.ChargeFlow(1 + len(inputs[at]) + len(block.Accesses) + len(block.UnknownWrites)); err != nil {
			return err
		}
		out := maps.Clone(inputs[at])
		analysis.transfer(out, block)
		for i, edge := range block.Successors {
			if err := g.ChargeFlow(1 + len(out) + len(inputs[edge.To])); err != nil {
				return err
			}
			incoming := out
			guarded := edge.Guard != nil && analysis.guard != nil
			current := inputs[edge.To]
			// A guard mutates its input and a first arrival retains it.
			// The last successor can take ownership of the private output.
			if i+1 < len(block.Successors) && (guarded || current == nil) {
				incoming = maps.Clone(out)
			}
			if guarded {
				if err := analysis.guard(incoming, edge.Guard, g); err != nil {
					return err
				}
			}
			if current == nil {
				inputs[edge.To] = incoming
				work.Schedule(&blocks[edge.To])
				continue
			}
			changed, err := analysis.join(current, incoming, g)
			if err != nil {
				return err
			}
			if changed {
				work.Schedule(&blocks[edge.To])
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return inputs, nil
}
