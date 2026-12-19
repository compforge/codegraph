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
		flow.Entries = flow.GuardedEntries()
		if len(flow.Entries) == 0 {
			continue
		}
		groups := g.Index.Reaching[path].Members.Groups
		inputs, err := solveForward(ctx, g, flow, forwardAnalysis[conditionState]{
			transfer: func(s conditionState, b ir.BasicBlock) { s.apply(b, nil, groups) },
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
			state.apply(flow.Blocks[at], conditions, groups)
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
	switch p.Kind {
	case ir.InstanceOf:
		if p.Class == nil {
			return nil
		}
	case ir.NullishCheck:
		if !p.Positive {
			p.Nullability = ir.AnyNullability &^ p.Nullability
			p.Positive = true
		}
	case ir.Truthiness:
		// A truthy field can discriminate its owner and prove the value
		// itself present. A falsy value need not be nullish.
		if p.Positive {
			path := p.Path
			if p.Member != "" {
				if path != "" {
					path += "."
				}
				path += p.Member
			}
			fact := ir.Predicate{Kind: ir.NullishCheck, Path: path, Positive: true, Nullability: ir.MayBePresent}
			if err := env.constrain(guard.Variable, fact, g); err != nil {
				return err
			}
		}
		if p.Member == "" {
			return nil
		}
	}
	return env.constrain(guard.Variable, p, g)
}

// +spec=Successive guards intersect the allowed values. At a join, take
// their union so only exclusions shared by all predecessors survive.
// +link=component://docs/analysis.md#空值收窄
func (env conditionState) constrain(variable ir.FlowVariable, p ir.Predicate, g *ir.Graph) error {
	prev := env[variable]
	if err := g.ChargeFlow(len(prev)); err != nil {
		return err
	}
	for i, q := range prev {
		if !sameSubject(p, q) {
			continue
		}
		if p.Kind == ir.NullishCheck {
			if mask := p.Nullability & q.Nullability; mask != q.Nullability {
				next := slices.Clone(prev)
				next[i].Nullability = mask
				env[variable] = next
			}
			return nil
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
				env[variable] = next
			}
			return nil
		}
		if maps.Equal(p.Values, q.Values) {
			return nil
		}
	}
	env[variable] = append(slices.Clip(prev), p)
	return nil
}

func (env conditionState) apply(block ir.BasicBlock, conditions map[ir.Span]ir.FlowCondition, groups map[ir.FlowVariable]*ir.ReceiverGroup) {
	if block.Barrier != ir.NoBarrier {
		clear(env)
	}
	for _, a := range block.Accesses {
		switch a.Kind {
		case ir.LoadName:
			if cond, ok := env[a.Variable]; ok && conditions != nil {
				conditions[a.Span] = cond
			}
		case ir.CaptureName, ir.CallArgumentSite:
			// Creating a closure neither executes its reads nor changes guards.
			continue
		case ir.StoreMember:
			// A write through any possible alias invalidates member
			// predicates. The binding of each object remains intact.
			group := groups[a.Variable]
			for variable, predicates := range env {
				if variable != a.Variable && (group == nil || groups[variable] != group) {
					continue
				}
				var keep ir.FlowCondition
				for _, p := range predicates {
					if p.Member == "" && p.Path == "" {
						keep = append(keep, p)
					}
				}
				env.set(variable, keep)
			}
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
				case p.Kind == ir.NullishCheck:
					if mask := p.Nullability | q.Nullability; mask != p.Nullability {
						weaker = true
						if mask == ir.AnyNullability {
							continue
						}
						p.Nullability = mask
					}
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
