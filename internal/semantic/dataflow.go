package semantic

import (
	"context"
	"maps"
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
	queued := make([]bool, len(flow.Blocks))
	queue := make([]int, 0, len(flow.Blocks))
	enqueue := func(at int) {
		if !queued[at] {
			queued[at] = true
			queue = append(queue, at)
		}
	}
	for _, at := range flow.Entries {
		inputs[at] = make(S)
		enqueue(at)
	}
	for len(queue) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		at := queue[0]
		queue = queue[1:]
		queued[at] = false
		block := flow.Blocks[at]
		if err := g.chargeFlow(1 + len(inputs[at]) + len(block.Accesses) + len(block.UnknownWrites)); err != nil {
			return nil, err
		}
		out := maps.Clone(inputs[at])
		analysis.transfer(out, block)
		for _, edge := range block.Successors {
			if err := g.chargeFlow(1 + len(out) + len(inputs[edge.To])); err != nil {
				return nil, err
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
				enqueue(edge.To)
				continue
			}
			changed, err := analysis.join(current, incoming, g)
			if err != nil {
				return nil, err
			}
			if changed {
				enqueue(edge.To)
			}
		}
	}
	return inputs, ctx.Err()
}
