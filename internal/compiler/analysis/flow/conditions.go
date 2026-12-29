package flow

import (
	"context"
	"slices"

	"github.com/compforge/codegraph/internal/ir"
)

// +spec=Every continuing predecessor must support the fact reaching a load.
// +why=Reads share immutable conditions. Never mutate a predecessor or sibling path.
// +link=component://docs/compiler/analysis.md#控制流与类型收窄
// +case=component://internal/compiler/analysis/flow/conditions_test.go
func FindConditions(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	for _, path := range paths {
		flow := g.Preparation.GuardFlows[path]
		flow.Entries = flow.GuardedEntries()
		if len(flow.Entries) == 0 {
			continue
		}
		inputs, err := solveForward(ctx, g, flow, forwardAnalysis[conditionState]{
			transfer: func(s conditionState, b ir.BasicBlock) { s.apply(b, nil) },
			guard:    conditionState.assume,
			join:     conditionState.join,
		})
		if err != nil {
			return err
		}
		conditions := make(map[ir.Span]ir.FlowCondition)
		record := func(read ir.FlowAccess, cond ir.FlowCondition) error {
			if local := conditions[read.Span]; len(local) != 0 {
				if err := g.ChargeFlow(len(local) + len(cond)); err != nil {
					return err
				}
				cond = slices.Concat(local, cond)
			}
			conditions[read.Span] = cond
			return nil
		}
		for at, state := range inputs {
			if state == nil {
				continue
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := state.apply(flow.Blocks[at], record); err != nil {
				return err
			}
			if len(conditions) > g.Remaining(limit) {
				return ir.ErrEvidenceLimit
			}
		}
		g.RecordConditions(path, conditions)
		// Expression inference can still request an operand, but the last
		// consumer of block topology has completed.
		g.Preparation.GuardFlows[path] = ir.ControlFlow{Operands: flow.Operands}
	}
	return ctx.Err()
}

type conditionState map[ir.FlowVariable]ir.FlowCondition

func (env conditionState) assume(guard *ir.Guard, g *ir.Graph) error {
	test := guard.InstanceTest
	if test.Target == nil {
		return nil
	}
	facts := env[guard.Variable]
	if err := g.ChargeFlow(len(facts)); err != nil {
		return err
	}
	for _, prev := range facts {
		if sameTest(prev, test) {
			return nil
		}
	}
	env[guard.Variable] = append(slices.Clip(facts), test)
	return nil
}

func (env conditionState) apply(block ir.BasicBlock, record func(ir.FlowAccess, ir.FlowCondition) error) error {
	if block.Barrier != ir.NoBarrier {
		clear(env)
	}
	for _, a := range block.Accesses {
		switch a.Kind {
		case ir.LoadName:
			if cond := env[a.Variable]; len(cond) != 0 && record != nil {
				if err := record(a, cond); err != nil {
					return err
				}
			}
		case ir.StoreName, ir.DeleteName:
			delete(env, a.Variable)
		}
	}
	return nil
}

// Compare bound types, not the source sites that named them.
func sameTest(a, b ir.InstanceTest) bool {
	return a.Positive == b.Positive && (a.Target == b.Target || a.Target.SameType(*b.Target))
}

// +spec=Keep only tests proven on every incoming path at the weakest
// shared confidence. A different class or polarity is not a match.
// +link=component://docs/compiler/analysis.md#控制流与类型收窄
func (env conditionState) join(other conditionState, g *ir.Graph) (bool, error) {
	changed := false
	for name, current := range env {
		incoming := other[name]
		var common ir.FlowCondition
		weaker := false
		for _, p := range current {
			if err := g.ChargeFlow(1 + len(incoming)); err != nil {
				return false, err
			}
			for _, q := range incoming {
				if !sameTest(p, q) {
					continue
				}
				if p.Target.Confidence.Weaker(q.Target.Confidence) != p.Target.Confidence {
					p = q
					weaker = true
				}
				common = append(common, p)
				break
			}
		}
		if weaker || len(current) != len(common) {
			changed = true
			if len(common) == 0 {
				delete(env, name)
			} else {
				env[name] = common
			}
		}
	}
	return changed, nil
}
