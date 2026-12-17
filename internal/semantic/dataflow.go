package semantic

import (
	"context"
	"maps"

	"github.com/compforge/codegraph/internal/analysis/fixpoint"
)

func (g *Graph) chargeFlow(n int) error {
	if limit := g.Index.limits.FlowSteps; limit > 0 && n > limit-g.FlowSteps {
		return &LimitError{"FlowSteps", g.FlowSteps, n, limit}
	}
	g.FlowSteps += n
	return nil
}

// Transfer mutates a private copy of the block input. Join grows a may
// analysis or weakens a must analysis and reports whether the input changed.
type forwardAnalysis[S any] struct {
	transfer func(S, BasicBlock)
	guard    func(S, *TypeGuard)
	join     func(S, S, *Graph) (bool, error)
}

// +spec=Only reachable paths participate in joins. Nil denotes an unreached
// block, while an empty map denotes a reached block without known facts.
// +why=A loop may change a read before a store even when the store leaves
// the same output. Materialize reads from final inputs after convergence.
// +link=component://docs/compiler.md#数据流求解
func solveForward[V any, S ~map[FlowVariable]V](ctx context.Context, g *Graph, flow ControlFlow, analysis forwardAnalysis[S]) ([]S, error) {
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
		if err := g.chargeFlow(1 + len(inputs[at]) + len(block.Accesses) + len(block.UnknownWrites)); err != nil {
			return err
		}
		out := maps.Clone(inputs[at])
		analysis.transfer(out, block)
		for _, edge := range block.Successors {
			if err := g.chargeFlow(1 + len(out) + len(inputs[edge.To])); err != nil {
				return err
			}
			incoming := out
			guarded := edge.Guard != nil && analysis.guard != nil
			if guarded {
				incoming = maps.Clone(out)
				analysis.guard(incoming, edge.Guard)
			}
			current := inputs[edge.To]
			if current == nil {
				if !guarded {
					incoming = maps.Clone(incoming)
				}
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
