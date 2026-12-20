package flow

import (
	"slices"

	"github.com/compforge/codegraph/internal/ir"
)

// +spec=Direct dispatch and fallthrough are distinct predecessors.
// Falling into a body neither re-evaluates its label nor assumes its guard.
// +link=component://docs/analysis.md#结构化控制流
func (b *builder) selection(at int, s *ir.FlowSwitch, outer targets) int {
	if b.err = b.graph.ChargeFlow(len(s.Cases)); b.err != nil {
		return -1
	}
	entries := make([]int, len(s.Cases))
	unmatched := b.dispatch(at, s, entries, outer)
	if b.err != nil {
		return -1
	}
	var exits jumps
	dst := outer
	dst.breaks = &exits
	previous := -1
	for i, c := range s.Cases {
		entry := entries[i]
		if c.Default {
			entry, unmatched = unmatched, -1
		}
		previous = b.sequence(b.Join(entry, previous), c.Body, dst)
		if b.err != nil {
			return -1
		}
		if !c.Fallthrough && previous >= 0 {
			exits.add(previous)
			previous = -1
		}
	}
	return exits.join(b, b.Join(unmatched, previous))
}

// Literal dispatch carries a set on the unmatched edge. A computed label
// instead runs on the unmatched path, in source order, even after default.
func (b *builder) dispatch(at int, s *ir.FlowSwitch, entries []int, dst targets) int {
	ordered := slices.ContainsFunc(s.Cases, func(c ir.SwitchCase) bool { return !c.Default && c.Value.Kind == "" })
	seen := ir.LiteralSet{}
	var group ir.LiteralSet
	var matched, all ir.RuntimeKinds
	for i, c := range s.Cases {
		if c.Default {
			continue
		}
		entries[i] = -1
		_, duplicate := seen[c.Value]
		if c.Value.Kind != "" {
			seen[c.Value] = struct{}{}
		}
		if ordered {
			if duplicate {
				continue
			}
			at = b.sequence(at, c.Evaluate, dst)
			if at < 0 {
				return -1
			}
			var guard *ir.Guard
			if s.Tag != nil && s.Tag.Kind == ir.LiteralMatch {
				match := *s.Tag
				match.Operand, match.Dispatch = c.Site, s
				guard = &match
			}
			entries[i], at = b.Split(at, c.Site, guard, true)
			continue
		}
		if !duplicate {
			if group == nil {
				group = ir.LiteralSet{}
			}
			group[c.Value] = struct{}{}
			matched |= c.Kinds
			all |= c.Kinds
		}
		// Consecutive empty labels share one destination. Grouping
		// avoids growing a union through a chain of empty join blocks.
		if len(c.Body) == 0 && c.Fallthrough && i+1 < len(s.Cases) && !s.Cases[i+1].Default {
			continue
		}
		if len(group) == 0 {
			continue
		}
		edge := ir.FlowEdge{Condition: c.Site, Truth: true}
		if s.Tag != nil {
			match := *s.Tag
			match.Positive = true
			if match.Kind == ir.RuntimeCheck {
				match.Kinds = matched
			} else {
				match.Values = group
			}
			edge.Guard = &match
		}
		entries[i] = b.Branch(at, edge)
		group = nil
		matched = 0
	}
	if ordered || len(seen) == 0 {
		return at
	}
	if s.Tag == nil {
		return b.Branch(at, ir.FlowEdge{Condition: s.Site})
	}
	miss := *s.Tag
	miss.Positive = false
	if miss.Kind == ir.RuntimeCheck {
		miss.Kinds = all
	} else {
		miss.Values = seen
	}
	return b.Branch(at, ir.FlowEdge{Condition: s.Site, Guard: &miss})
}
