package analysis

import (
	"context"
	"errors"
	"testing"
)

// +case=An independent seed can reach both sides of a cycle. Repeated proofs neither duplicate nor promote a candidate.
func TestTypeFlowFixedPoint(t *testing.T) {
	a, b, c := ExpressionKey{Path: "a"}, ExpressionKey{Path: "b"}, ExpressionKey{Path: "c"}
	x, y := SymbolID{DeclarationRef("lib", 0)}, SymbolID{DeclarationRef("lib", 1)}
	flow := NewTypeFlow(100)
	rule := func(e ExpressionKey, read ReadType) (TypeSet, error) {
		switch e {
		case a:
			return append(TypeSet{{Symbol: x, Confidence: Speculative}}, read(b)...), nil
		case b:
			set := append(TypeSet(nil), read(a)...)
			return append(set, read(c)...), nil
		default:
			return TypeSet{{Symbol: x, Confidence: Constrained}, {Symbol: y, Confidence: Exact}}, nil
		}
	}
	got, err := flow.TypeOf(t.Context(), a, rule)
	if err != nil || len(got) != 2 || got[0].Symbol != x || got[0].Confidence != Constrained || got[1].Symbol != y {
		t.Fatalf("fixed point %+v: %v", got, err)
	}
	steps := flow.Steps
	other, err := flow.TypeOf(t.Context(), b, rule)
	if err != nil || flow.Steps != steps || len(other) != 2 || other[0].Confidence != Constrained {
		t.Fatalf("cached %+v: %v", other, err)
	}
}

func TestUnknownCycleAndAtomicTypeBudget(t *testing.T) {
	a, b := ExpressionKey{Path: "a"}, ExpressionKey{Path: "b"}
	rule := func(e ExpressionKey, read ReadType) (TypeSet, error) {
		if e == a {
			return read(b), nil
		}
		return read(a), nil
	}
	flow := NewTypeFlow(2)
	got, err := flow.TypeOf(t.Context(), a, rule)
	if err != nil || len(got) != 0 || flow.Steps != 2 || len(flow.known) != 2 {
		t.Fatalf("unsupported cycle %v %v", got, err)
	}
	small := NewTypeFlow(1)
	var limit *LimitError
	if _, err := small.TypeOf(t.Context(), a, rule); !errors.As(err, &limit) || limit.Resource != "TypeSteps" || len(small.known) != 0 {
		t.Fatalf("budget: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := flow.TypeOf(ctx, a, rule); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

// +case=Applications of the same interface in different files can carry different type arguments at identical offsets.
func TestTypeSetKeepsApplicationSites(t *testing.T) {
	task := Type{Symbol: SymbolID{DeclarationRef("api", 0)}, Application: ExpressionKey{Path: "one"}, Confidence: Constrained}
	other := task
	other.Application.Path = "two"
	var set TypeSet
	if !set.merge(task) || !set.merge(other) || set.merge(task) || len(set) != 2 {
		t.Fatalf("unexpected type applications: %+v", set)
	}
}

// +case=Filters are part of the inferred type. Repeated extraction of a restriction must not create an extra candidate.
func TestTypeSetKeepsMemberFilters(t *testing.T) {
	var set TypeSet
	with := func(include bool, name string) Type {
		return Type{Symbol: SymbolID{DeclarationRef("api", 0)}, Filters: []MemberFilter{{Include: include, Names: []string{name}}}, Confidence: Constrained}
	}
	if !set.merge(with(true, "run")) || set.merge(with(true, "run")) || !set.merge(with(false, "run")) || !set.merge(with(true, "stop")) || len(set) != 3 {
		t.Fatalf("unexpected member filters: %+v", set)
	}
}
