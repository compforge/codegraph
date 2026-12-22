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
	}
	return ctx.Err()
}

type conditionState map[ir.FlowVariable]ir.FlowCondition

func (env conditionState) assume(guard *ir.Guard, g *ir.Graph) error {
	p := guard.Predicate
	switch p.Kind {
	case ir.InstanceOf, ir.TypeTest, ir.Assertion:
		if p.Target == nil {
			return nil
		}
	case ir.RuntimeCheck:
		if !p.Positive {
			p.Kinds = ir.AnyRuntimeKind &^ p.Kinds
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
			fact := ir.Predicate{Kind: ir.RuntimeCheck, Path: path, Positive: true, Kinds: ir.MayBePresent}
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
		if p.Kind == ir.RuntimeCheck {
			if mask := p.Kinds & q.Kinds; mask != q.Kinds {
				next := slices.Clone(prev)
				next[i].Kinds = mask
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

// Target identity is independent of the position of the tested operand.
func sameSubject(p, q ir.Predicate) bool {
	if p.Kind != q.Kind || p.Positive != q.Positive || p.Path != q.Path || p.Member != q.Member {
		return false
	}
	return p.Target == q.Target || p.Target != nil && q.Target != nil && p.Target.SameType(*q.Target)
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
				case p.Kind == ir.RuntimeCheck:
					if mask := p.Kinds | q.Kinds; mask != p.Kinds {
						weaker = true
						if mask == ir.AnyRuntimeKind {
							continue
						}
						p.Kinds = mask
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
				case p.Target != nil && p.Target.Confidence.Weaker(q.Target.Confidence) != p.Target.Confidence:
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
