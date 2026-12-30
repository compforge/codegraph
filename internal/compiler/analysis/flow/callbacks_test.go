package flow

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=Two injections of one target survive aliases and forwarding. The
// slot, original operand, factory application and direct copy stay distinct.
// +link=component://docs/compiler/analysis.md#跨函数值流
func TestCallbackProvenance(t *testing.T) {
	type source = ir.CallbackSource[ir.SourceLocation]
	at := func(n int) ir.SourceLocation {
		return ir.SourceLocation{Path: "app", Span: ir.Span{Start: n, End: n + 1}}
	}
	entry, pass, alias, work, other, result := at(1), at(2), at(3), at(4), at(5), at(6)
	target := ir.DeclarationRef("jobs", 0)
	callee := ir.DeclarationRef("api", 0)
	values := &ir.ValueFlow{Arguments: map[ir.Span][]ir.Span{}}
	arg := func(n int, value ir.SourceLocation) ir.SourceLocation {
		site := at(n)
		values.Arguments[site.Span] = []ir.Span{at(99).Span, value.Span}
		return site
	}
	arguments := func(sites ...ir.SourceLocation) ir.ArgumentSources {
		var index ir.ArgumentIndex
		entry := ir.SourceLocation{Path: callee.Path, Span: at(1).Span}
		for _, site := range sites {
			index.Add(callee, site, []ir.Span{{}, entry.Span})
		}
		return index.Lookup(entry)
	}
	first, second := arg(11, alias), arg(12, other)
	rejected := at(13)
	missing := at(14)
	sources := map[ir.SourceLocation]source{
		entry:  {Kind: ir.CallbackArguments, Arguments: arguments(arg(10, pass))},
		pass:   {Kind: ir.CallbackArguments, Arguments: arguments(first, rejected, arg(15, at(7)), second, first)},
		alias:  {Kind: ir.CallbackAlias, At: alias, Next: work},
		work:   {Kind: ir.CallbackBinding, Target: target, At: work},
		other:  {Kind: ir.CallbackBinding, Target: target, At: other},
		result: {Kind: ir.CallbackResult, At: result, Inputs: []ir.SourceLocation{entry}},
		at(7):  {Kind: ir.CallbackEmpty},
		at(8):  {Kind: ir.CallbackArguments, Arguments: arguments(rejected)},
		at(9):  {Kind: ir.CallbackArguments, Arguments: arguments(first, missing, arg(16, at(99)))},
		at(17): {Kind: ir.CallbackAlternatives, Inputs: []ir.SourceLocation{entry, at(18)}},
		at(18): {Kind: ir.CallbackForward, Next: at(17)},
		at(20): {Kind: ir.CallbackArguments},
		at(21): {Kind: ir.CallbackAlternatives, Inputs: []ir.SourceLocation{entry, at(22)}},
		at(19): {Kind: ir.CallbackAlias, At: at(19), Next: entry},
	}
	g := ir.NewGraph(ir.AnalysisScope{Files: map[string]ir.Facts{"app": {Values: values}}}, ir.Limits{})
	rules := CallbackRules[ir.SourceLocation]{
		Admit: func(q ir.SourceLocation) bool { return q.End != 0 },
		Read: func(q ir.SourceLocation) (source, error) {
			if q == at(99) {
				t.Fatal("visited wrong slot or continued past missing input")
			}
			return sources[q], nil
		},
		Argument: func(_ ir.SourceLocation, actual ir.SourceLocation) ir.SourceLocation { return actual },
		Rejected: func(site ir.SourceLocation) bool { return site == rejected },
	}
	s := NewCallbackSolver(t.Context(), g, rules)
	check := func(q ir.SourceLocation, want []ir.CallbackCandidate) {
		t.Helper()
		got, err := s.Resolve(q)
		if err != nil || (got == nil) != (want == nil) || !slices.Equal(got, want) {
			t.Fatalf("read %v: got %#v, %v, want %#v", q, got, err, want)
		}
	}
	injected := []ir.CallbackCandidate{
		{Target: target, Source: alias, Basis: "callable_argument"},
		{Target: target, Source: other, Basis: "callable_argument"},
		{Target: target, Source: alias, Basis: "callable_argument"},
	}
	check(entry, injected)
	check(at(19), injected)
	factory := ir.CallbackCandidate{Target: target, Source: result, Basis: "callable_result"}
	check(result, []ir.CallbackCandidate{factory, factory, factory})
	check(entry, injected)
	check(work, []ir.CallbackCandidate{{Target: target, Source: work, Basis: "callable_binding"}})
	check(alias, []ir.CallbackCandidate{{Target: target, Source: alias, Basis: "callable_binding"}})
	check(at(8), []ir.CallbackCandidate{})
	check(at(9), nil)
	check(at(17), nil)
	check(at(20), nil)
	check(at(21), nil)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rules.Rejected = func(ir.SourceLocation) bool { cancel(); return true }
	if got, err := NewCallbackSolver(ctx, g, rules).Resolve(at(8)); !errors.Is(err, context.Canceled) || got != nil {
		t.Fatalf("cancel during rejection: %v, %v", got, err)
	}
}

// +case=The two cache policies differ by one charged read. A failed
// candidate merge never publishes a partial proof.
func TestCallbackFlowLimit(t *testing.T) {
	type source = ir.CallbackSource[int]
	for _, charge := range []bool{false, true} {
		steps := 4 // Two reads and two one-candidate merges.
		if charge {
			steps++
		}
		for _, limit := range []int{steps - 1, steps} {
			g := ir.NewGraph(ir.AnalysisScope{}, ir.Limits{FlowSteps: limit})
			reads := 0
			s := NewCallbackSolver(t.Context(), g, CallbackRules[int]{
				ChargeCacheHits: charge,
				Admit:           func(q int) bool { return q != 0 },
				Read: func(q int) (source, error) {
					reads++
					if q == 1 {
						return source{Kind: ir.CallbackAlternatives, Inputs: []int{2, 2}}, nil
					}
					return source{Kind: ir.CallbackBinding, Target: ir.DeclarationRef("jobs", 0)}, nil
				},
			})
			if got, err := s.Resolve(0); err != nil || got != nil || g.FlowSteps != 0 || reads != 0 {
				t.Fatalf("denied read: %v, %v", got, err)
			}
			got, err := s.Resolve(1)
			if reads != 2 || g.FlowSteps != limit {
				t.Fatalf("reads %d, steps %d, limit %d", reads, g.FlowSteps, limit)
			}
			if limit == steps {
				if err != nil || len(got) != 2 {
					t.Fatal(got, err)
				}
			} else {
				var e *ir.LimitError
				if got != nil || !errors.As(err, &e) || *e != (ir.LimitError{Resource: "FlowSteps", Used: limit, Adding: 1, Limit: limit}) {
					t.Fatal(got, err)
				}
			}
		}
	}
}

// +case=Revisiting a source with a longer path stops recursion, yet a
// later independent query can resolve a different path at the same site.
func TestCallbackGrowingSelector(t *testing.T) {
	type query struct{ site, path int }
	type source = ir.CallbackSource[query]
	g := ir.NewGraph(ir.AnalysisScope{}, ir.Limits{FlowSteps: 3})
	s := NewCallbackSolver(t.Context(), g, CallbackRules[query]{
		Admit:    func(query) bool { return true },
		CycleKey: func(q query) query { return query{site: q.site} },
		Read: func(q query) (source, error) {
			if q.path == 1 {
				return source{Kind: ir.CallbackBinding, Target: ir.DeclarationRef("impl", 0)}, nil
			}
			return source{Kind: ir.CallbackForward, Next: query{q.site, q.path + 1}}, nil
		},
	})
	if got, err := s.Resolve(query{1, 0}); got != nil || err != nil {
		t.Fatal(got, err)
	}
	if got, err := s.Resolve(query{1, 1}); len(got) != 1 || err != nil || g.FlowSteps != 3 {
		t.Fatal(got, err, g.FlowSteps)
	}
}
