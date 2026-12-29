package flow

import (
	"context"
	"maps"

	"github.com/compforge/codegraph/internal/compiler/analysis/fixpoint"
	"github.com/compforge/codegraph/internal/ir"
)

// Transfer applies writes to a private block state. Join grows a may
// analysis or weakens a must analysis and reports whether the input changed.
type forwardAnalysis[S any] struct {
	transfer func(S, ir.BasicBlock)
	guard    func(S, *ir.Guard, *ir.Graph) error
	join     func(S, S, *ir.Graph) (bool, error)
}

// Multiple block inputs may point at one immutable state. A transfer or
// join that needs to write must first acquire its own copy.
type flowState[S any] struct {
	facts  S
	shared bool
}

func writesState(b ir.BasicBlock) bool {
	if b.Barrier != ir.NoBarrier || len(b.UnknownWrites) != 0 {
		return true
	}
	for _, a := range b.Accesses {
		if a.Kind != ir.LoadName {
			return true
		}
	}
	return false
}

func cloneState[V any, S ~map[ir.FlowVariable]V](g *ir.Graph, s *flowState[S]) (*flowState[S], error) {
	if err := g.ChargeFlow(len(s.facts)); err != nil {
		return nil, err
	}
	return &flowState[S]{facts: maps.Clone(s.facts)}, nil
}

// +spec=Rejoining the same snapshot is a no-op. A different predecessor
// can change the destination without changing an earlier branch or loop input.
// +link=component://docs/compiler/analysis.md#数据流求解
func mergeInput[V any, S ~map[ir.FlowVariable]V](g *ir.Graph, analysis forwardAnalysis[S], inputs []*flowState[S], to int, incoming *flowState[S]) (bool, error) {
	current := inputs[to]
	if current == nil {
		inputs[to] = incoming
		return true, nil
	}
	if current == incoming {
		return false, nil
	}
	if err := g.ChargeFlow(len(current.facts) + len(incoming.facts)); err != nil {
		return false, err
	}
	if current.shared {
		var err error
		current, err = cloneState(g, current)
		if err != nil {
			return false, err
		}
		inputs[to] = current
	}
	return analysis.join(current.facts, incoming.facts, g)
}

// +spec=Only reachable paths participate in joins. Nil denotes an unreached
// block, while an empty map denotes a reached block without known facts.
// +why=A loop may change a read before a store even when the store leaves
// the same output. Materialize reads from final inputs after convergence.
// +link=component://docs/compiler/README.md#数据流求解
func solveForward[V any, S ~map[ir.FlowVariable]V](ctx context.Context, g *ir.Graph, flow ir.ControlFlow, analysis forwardAnalysis[S]) ([]S, error) {
	inputs := make([]*flowState[S], len(flow.Blocks))
	var work fixpoint.Worklist[int]
	blocks := make([]fixpoint.Task[int], len(flow.Blocks))
	// Lowering usually places a join after both arms. A first sweep in
	// block order coalesces their updates. Back edges reschedule as usual.
	for i := range blocks {
		blocks[i].State = i
		work.Schedule(&blocks[i])
	}
	for _, at := range flow.Entries {
		inputs[at] = &flowState[S]{facts: make(S)}
	}
	err := work.Solve(ctx, func(task *fixpoint.Task[int]) error {
		at := task.State
		if inputs[at] == nil {
			return nil
		}
		block := flow.Blocks[at]
		if err := g.ChargeFlow(1 + len(block.Accesses) + len(block.UnknownWrites)); err != nil {
			return err
		}
		if len(block.Successors) == 0 {
			return nil // Terminal accesses are replayed after convergence.
		}
		out := inputs[at]
		if writesState(block) {
			var err error
			out, err = cloneState(g, out)
			if err != nil {
				return err
			}
			analysis.transfer(out.facts, block)
		} else {
			out.shared = true
		}
		if len(block.Successors) > 1 {
			out.shared = true
		}
		for _, edge := range block.Successors {
			if err := g.ChargeFlow(1); err != nil {
				return err
			}
			incoming := out
			if edge.Guard != nil && analysis.guard != nil {
				if out.shared {
					var err error
					incoming, err = cloneState(g, out)
					if err != nil {
						return err
					}
				}
				if err := analysis.guard(incoming.facts, edge.Guard, g); err != nil {
					return err
				}
			}
			changed, err := mergeInput(g, analysis, inputs, edge.To, incoming)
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
	// Replay can mutate inputs even for stores omitted from propagation.
	states := make([]S, len(inputs))
	for at, in := range inputs {
		if in == nil {
			continue
		}
		if in.shared && writesState(flow.Blocks[at]) {
			in, err = cloneState(g, in)
			if err != nil {
				return nil, err
			}
		}
		states[at] = in.facts
	}
	return states, nil
}
