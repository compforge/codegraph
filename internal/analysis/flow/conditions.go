package flow

import (
	"context"
	"slices"

	"github.com/compforge/codegraph/internal/ir"
)

// +spec=Only predicates common to every continuing predecessor reach a load.
// +why=Reads share immutable conditions. Never mutate a predecessor or sibling path.
// +link=component://docs/analysis.md#控制流与类型收窄
// +case=component://internal/analysis/flow/conditions_test.go
func FindConditions(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	for _, path := range paths {
		flow := g.Flow[path]
		if !flow.HasGuards() {
			continue
		}
		inputs, err := solveForward(ctx, g, flow, forwardAnalysis[conditionState]{
			transfer: func(s conditionState, b ir.BasicBlock) { s.apply(b, nil) },
			guard:    conditionState.assume,
			join:     conditionState.intersect,
		})
		if err != nil {
			return err
		}
		conditions := make(map[ir.Span]ir.FlowCondition)
		for at, state := range inputs {
			if state == nil {
				continue
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			state.apply(flow.Blocks[at], conditions)
			if len(conditions) > g.Remaining(limit) {
				return ir.ErrEvidenceLimit
			}
		}
		g.RecordConditions(path, conditions)
	}
	return ctx.Err()
}

type conditionState map[ir.FlowVariable]ir.FlowCondition

func (env conditionState) assume(guard *ir.Guard, g *ir.Graph) error {
	p := guard.Predicate
	if p.Kind == ir.InstanceOf && p.Class == nil {
		return nil
	}
	prev := env[guard.Variable]
	if err := g.ChargeFlow(len(prev)); err != nil {
		return err
	}
	if !slices.ContainsFunc(prev, func(q ir.Predicate) bool { return samePredicate(p, q) }) {
		env[guard.Variable] = append(slices.Clip(prev), p)
	}
	return nil
}

func (env conditionState) apply(block ir.BasicBlock, conditions map[ir.Span]ir.FlowCondition) {
	if block.Barrier != ir.NoBarrier {
		clear(env)
	}
	for _, a := range block.Accesses {
		switch a.Kind {
		case ir.LoadName:
			if cond, ok := env[a.Variable]; ok && conditions != nil {
				conditions[a.Span] = cond
			}
		case ir.StoreMember:
			// A field mutation does not rebind the object itself.
			var keep ir.FlowCondition
			for _, p := range env[a.Variable] {
				if p.Member == "" {
					keep = append(keep, p)
				}
			}
			env.set(a.Variable, keep)
		default:
			delete(env, a.Variable)
		}
	}
}

func (env conditionState) set(name ir.FlowVariable, cond ir.FlowCondition) {
	if len(cond) == 0 {
		delete(env, name)
	} else {
		env[name] = cond
	}
}

// Class identity is independent of the position of the tested operand.
func samePredicate(p, q ir.Predicate) bool {
	if p == q {
		return true
	}
	return p.Kind == ir.InstanceOf && q.Kind == ir.InstanceOf && p.Positive == q.Positive && p.Class != nil && q.Class != nil && p.Class.SameType(*q.Class)
}

func (env conditionState) intersect(other conditionState, g *ir.Graph) (bool, error) {
	changed := false
	for name, current := range env {
		incoming := other[name]
		var common ir.FlowCondition
		for _, p := range current {
			if err := g.ChargeFlow(1 + len(incoming)); err != nil {
				return false, err
			}
			for _, q := range incoming {
				if !samePredicate(p, q) {
					continue
				}
				if p.Class != nil && p.Class.Confidence.Weaker(q.Class.Confidence) != p.Class.Confidence {
					p = q
				}
				common = append(common, p)
				break
			}
		}
		if !slices.Equal(current, common) {
			changed = true
			env.set(name, common)
		}
	}
	return changed, nil
}
