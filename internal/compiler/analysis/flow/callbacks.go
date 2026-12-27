package flow

import (
	"context"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

// CallbackRules projects one read at a time. Argument carries the current
// selection into the caller. Rejected calls supply no operand at all.
type CallbackRules[Q comparable] struct {
	Admit    func(Q) bool
	Read     func(Q) (ir.CallbackSource[Q], error)
	Argument func(Q, ir.SourceLocation) Q
	Rejected func(ir.SourceLocation) bool
	// A selector may grow on each trip around a cycle. Only the active
	// chain uses this coarser identity. Results always use the full key.
	CycleKey        func(Q) Q
	ChargeCacheHits bool
}

// CallbackSolver is scoped to one stable set of calls and writes.
type CallbackSolver[Q comparable] struct {
	ctx    context.Context
	graph  *ir.Graph
	rules  CallbackRules[Q]
	cache  map[Q][]ir.CallbackCandidate
	active map[Q]bool
}

func NewCallbackSolver[Q comparable](ctx context.Context, g *ir.Graph, rules CallbackRules[Q]) *CallbackSolver[Q] {
	s := &CallbackSolver[Q]{ctx: ctx, graph: g, rules: rules, cache: make(map[Q][]ir.CallbackCandidate)}
	if rules.CycleKey != nil {
		s.active = make(map[Q]bool)
	}
	return s
}

// Resolve returns immutable candidates in source order. A nil result is
// unknown. A non-nil empty result is complete and contributes no target.
func (s *CallbackSolver[Q]) Resolve(q Q) ([]ir.CallbackCandidate, error) {
	if err := s.ctx.Err(); err != nil {
		return nil, err
	}
	if !s.rules.Admit(q) {
		return nil, nil
	}
	cached, ok := s.cache[q]
	if !ok || s.rules.ChargeCacheHits {
		if err := s.graph.ChargeFlow(1); err != nil {
			return nil, err
		}
	}
	if ok {
		return cached, nil
	}
	if s.rules.CycleKey != nil {
		key := s.rules.CycleKey(q)
		if s.active[key] {
			return nil, nil
		}
		s.active[key] = true
		defer delete(s.active, key)
	}
	src, err := s.rules.Read(q)
	if err != nil {
		return nil, err
	}
	// An exact cycle cannot provide independent evidence.
	s.cache[q] = nil
	result, err := s.solve(q, src)
	if err != nil {
		delete(s.cache, q)
		return nil, err
	}
	s.cache[q] = result
	return result, nil
}

func (s *CallbackSolver[Q]) solve(q Q, src ir.CallbackSource[Q]) ([]ir.CallbackCandidate, error) {
	switch src.Kind {
	case ir.CallbackEmpty:
		return []ir.CallbackCandidate{}, nil
	case ir.CallbackBinding:
		return []ir.CallbackCandidate{{Target: src.Target, Source: src.At, Basis: "callable_binding"}}, nil
	case ir.CallbackForward, ir.CallbackAlias:
		part, err := s.Resolve(src.Next)
		if src.Kind == ir.CallbackAlias && len(part) == 1 && part[0].Basis == "callable_binding" {
			c := part[0]
			c.Source = src.At
			return []ir.CallbackCandidate{c}, nil
		}
		return part, err
	case ir.CallbackArguments, ir.CallbackAlternatives, ir.CallbackResult:
		return s.join(q, src)
	default:
		return nil, nil
	}
}

// +spec=Every observed operand must be explained. Only the first injection
// of a binding establishes argument evidence. A factory result identifies
// its application even when it returns a forwarded argument.
// +link=component://docs/compiler/analysis.md#跨函数值流
func (s *CallbackSolver[Q]) join(q Q, src ir.CallbackSource[Q]) ([]ir.CallbackCandidate, error) {
	n := len(src.Inputs)
	if src.Kind == ir.CallbackArguments {
		n = len(src.Arguments)
	}
	if n == 0 {
		return nil, nil
	}
	out := []ir.CallbackCandidate{}
	for i := range n {
		var input Q
		var at ir.SourceLocation
		if src.Kind == ir.CallbackArguments {
			arg := src.Arguments[i]
			if s.rules.Rejected != nil && s.rules.Rejected(arg.Site) {
				if err := s.ctx.Err(); err != nil {
					return nil, err
				}
				continue
			}
			at = arg.Operand(s.graph)
			input = s.rules.Argument(q, at)
		} else {
			input = src.Inputs[i]
		}
		part, err := s.Resolve(input)
		if err != nil || part == nil {
			return nil, err
		}
		if err := s.graph.ChargeFlow(len(part)); err != nil {
			return nil, err
		}
		for _, c := range part {
			if src.Kind == ir.CallbackArguments && c.Basis == "callable_binding" {
				c.Basis, c.Source = "callable_argument", at
			} else if src.Kind == ir.CallbackResult {
				c.Basis, c.Source = "callable_result", src.At
			}
			out = append(out, c)
		}
	}
	return out, nil
}
