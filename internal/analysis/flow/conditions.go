package flow

import (
	"context"
	"maps"
	"slices"
	"strings"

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
		transfer := conditionTransfer{members: g.Index.Reaching[path].Members, values: g.Scope.Files[path].Values}
		if err := transfer.indexAliases(g); err != nil {
			return err
		}
		inputs, err := solveForward(ctx, g, flow, forwardAnalysis[conditionState]{
			transfer: func(s conditionState, b ir.BasicBlock) { transfer.apply(s, b, nil) },
			guard:    conditionState.assume,
			join:     conditionState.join,
		})
		if err != nil {
			return err
		}
		conditions := make(map[ir.Span]ir.FlowCondition)
		record := func(read ir.FlowAccess, cond ir.FlowCondition) error {
			if read.Kind == ir.CaptureName {
				captured, err := captureConditions(g, path, read, cond)
				if err != nil || len(captured) == 0 {
					return err
				}
				cond = captured
			}
			// The creating and deferred bodies have independent entries.
			// Both proofs apply at the read, regardless of visitation order.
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
			if err := transfer.apply(state, flow.Blocks[at], record); err != nil {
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

type conditionState map[ir.FlowVariable]conditionEntry

// Facts hold now. An alias is a conditional proof, activated only by
// testing this binding while the original subject is still unchanged.
type conditionEntry struct {
	facts ir.FlowCondition
	alias *ir.Guard
}

func (env conditionState) assume(guard *ir.Guard, g *ir.Graph) error {
	for {
		if err := env.assumeGuard(guard, g); err != nil {
			return err
		}
		if guard.Kind != ir.Truthiness || guard.Path != "" || guard.Member != "" {
			return nil
		}
		alias := env[guard.Variable].alias
		if alias == nil {
			return nil
		}
		if err := g.ChargeFlow(1); err != nil {
			return err
		}
		next := *alias
		next.Positive = guard.Positive == alias.Positive
		guard = &next
	}
}

func (env conditionState) assumeGuard(guard *ir.Guard, g *ir.Graph) error {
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
	entry := env[variable]
	prev := entry.facts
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
				entry.facts = next
				env[variable] = entry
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
				entry.facts = next
				env[variable] = entry
			}
			return nil
		}
		if maps.Equal(p.Values, q.Values) {
			return nil
		}
	}
	entry.facts = append(slices.Clip(prev), p)
	env[variable] = entry
	return nil
}

type conditionTransfer struct {
	members    ir.MemberFlow
	values     *ir.ValueFlow
	aliases    map[ir.Span]*ir.Guard
	dependents map[ir.FlowVariable][]ir.FlowVariable
}

// The adapter records only stores consumed by a truth test. Index
// them by subject so rebinding one name visits only its dependents.
func (t *conditionTransfer) indexAliases(g *ir.Graph) error {
	if t.values == nil || len(t.values.ConditionAliases) == 0 {
		return nil
	}
	stores := t.values.ConditionAliases
	if err := g.ChargeFlow(len(stores)); err != nil {
		return err
	}
	t.aliases = make(map[ir.Span]*ir.Guard, len(stores))
	t.dependents = make(map[ir.FlowVariable][]ir.FlowVariable)
	for store, alias := range stores {
		subject := alias.Variable
		if subject == store.Variable || t.values.CapturedWrites[subject] {
			continue
		}
		if group := t.members.Groups[subject]; group != nil && group.Captured && invalidatesMember("", alias.Predicate) {
			continue
		}
		t.aliases[store.Span] = alias
		t.dependents[subject] = append(t.dependents[subject], store.Variable)
	}
	return nil
}

func (t *conditionTransfer) apply(env conditionState, block ir.BasicBlock, record func(ir.FlowAccess, ir.FlowCondition) error) error {
	if block.Barrier != ir.NoBarrier {
		clear(env)
	}
	for _, a := range block.Accesses {
		switch a.Kind {
		case ir.LoadName, ir.CaptureName:
			if cond := env[a.Variable].facts; len(cond) != 0 && record != nil {
				if err := record(a, cond); err != nil {
					return err
				}
			}
		case ir.CallArgumentSite:
			continue
		case ir.StoreMember:
			write, _ := memberWrite(t.values, t.members.Effects, a.Span)
			if write.Elements == nil {
				env.writeMember(a.Variable, write.Name, t.members.Groups)
			}
		case ir.StoreName, ir.DeleteName:
			delete(env, a.Variable)
			for _, name := range t.dependents[a.Variable] {
				entry := env[name]
				entry.alias = nil
				env.set(name, entry)
			}
			if alias := t.aliases[a.Span]; alias != nil {
				env[a.Variable] = conditionEntry{alias: alias}
			}
		}
	}
	return nil
}

func (env conditionState) writeMember(receiver ir.FlowVariable, key string, groups map[ir.FlowVariable]*ir.ReceiverGroup) {
	group := groups[receiver]
	matches := func(v ir.FlowVariable) bool {
		return v == receiver || group != nil && groups[v] == group
	}
	for variable, entry := range env {
		alias := entry.alias
		drop := alias != nil && matches(alias.Variable) && invalidatesMember(key, alias.Predicate)
		if drop {
			entry.alias = nil
		}
		if matches(variable) {
			var keep ir.FlowCondition
			for _, p := range entry.facts {
				if !invalidatesMember(key, p) {
					keep = append(keep, p)
				}
			}
			entry.facts = keep
		} else if !drop {
			continue
		}
		env.set(variable, entry)
	}
}

// +spec=A direct write preserves predicates on unrelated members. An
// unknown key can replace any member but never rebinds the root.
// +why=An alias can also denote an intermediate receiver in a cyclic object.
// +link=component://docs/analysis.md#控制流与类型收窄
func invalidatesMember(name string, p ir.Predicate) bool {
	// A user predicate can inspect any field, including one reached through an alias.
	if p.Kind == ir.TypeTest || p.Kind == ir.Assertion {
		return true
	}
	if name == "" {
		return p.Member != "" || p.Path != ""
	}
	if p.Member == name {
		return true
	}
	for part := range strings.SplitSeq(p.Path, ".") {
		if part == name {
			return true
		}
	}
	return false
}

func (env conditionState) set(name ir.FlowVariable, entry conditionEntry) {
	if len(entry.facts) == 0 && entry.alias == nil {
		delete(env, name)
	} else {
		env[name] = entry
	}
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
	for name, entry := range env {
		current, incoming := entry.facts, other[name].facts
		var common ir.FlowCondition
		// Each immutable store owns one guard shared across paths.
		weaker := entry.alias != nil && entry.alias != other[name].alias
		if weaker {
			entry.alias = nil
		}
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
			entry.facts = common
			env.set(name, entry)
		}
	}
	return changed, nil
}
