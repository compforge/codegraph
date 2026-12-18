package flow

import (
	"context"
	"maps"
	"slices"

	"github.com/compforge/codegraph/internal/ir"
)

// +spec=Every continuing predecessor must support the fact reaching a load.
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
			join:     conditionState.join,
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
	for i, q := range prev {
		if !sameSubject(p, q) {
			continue
		}
		if p.Kind == ir.LiteralMatch && p.Positive {
			// Sequential tests constrain the same value. A branch guard
			// supplies one literal, possibly refining a previous join.
			if len(q.Values) == 0 {
				return nil
			}
			if err := g.ChargeFlow(len(p.Values)); err != nil {
				return err
			}
			values := maps.Clone(p.Values)
			for value := range values {
				if _, ok := q.Values[value]; !ok {
					delete(values, value)
				}
			}
			if len(values) != len(q.Values) {
				next := slices.Clone(prev)
				next[i].Values = values
				env[guard.Variable] = next
			}
			return nil
		}
		if maps.Equal(p.Values, q.Values) {
			return nil
		}
	}
	env[guard.Variable] = append(slices.Clip(prev), p)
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
func sameSubject(p, q ir.Predicate) bool {
	if p.Kind != q.Kind || p.Positive != q.Positive || p.Path != q.Path || p.Member != q.Member {
		return false
	}
	return p.Class == q.Class || p.Class != nil && q.Class != nil && p.Class.SameType(*q.Class)
}

// +spec=At a join, positive alternatives for the same discriminant form a
// union. Unrelated predicates and unguarded paths cannot justify a match.
// +link=component://docs/analysis.md#控制流与类型收窄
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
				if !sameSubject(p, q) {
					continue
				}
				switch {
				case p.Kind == ir.LiteralMatch && p.Positive:
					if err := g.ChargeFlow(len(p.Values) + len(q.Values)); err != nil {
						return false, err
					}
					union := maps.Clone(p.Values)
					maps.Copy(union, q.Values)
					if len(union) > len(p.Values) {
						p.Values = union
						weaker = true
					}
				case !maps.Equal(p.Values, q.Values):
					continue
				case p.Class != nil && p.Class.Confidence.Weaker(q.Class.Confidence) != p.Class.Confidence:
					p = q
					weaker = true
				}
				common = append(common, p)
				break
			}
		}
		if weaker || len(current) != len(common) {
			changed = true
			env.set(name, common)
		}
	}
	return changed, nil
}
