package semantic

import (
	"context"
	"errors"
	"slices"
	"testing"
)

// +case=An independent seed can reach both sides of a cycle. Repeated proofs neither duplicate nor promote a candidate.
func TestValueGraphFixedPoint(t *testing.T) {
	a, b, c := ExpressionKey{Path: "a"}, ExpressionKey{Path: "b"}, ExpressionKey{Path: "c"}
	x, y := SymbolID{DeclarationRef("lib", 0)}, SymbolID{DeclarationRef("lib", 1)}
	flow := NewValueGraph(100)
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
	err := flow.Solve(t.Context(), a, rule)
	got := flow.Read(a)
	if err != nil || len(got) != 2 || got[0].Symbol != x || got[0].Confidence != Constrained || got[1].Symbol != y {
		t.Fatalf("fixed point %+v: %v", got, err)
	}
	steps := flow.Steps
	err = flow.Solve(t.Context(), b, rule)
	other := flow.Read(b)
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
	flow := NewValueGraph(2)
	err := flow.Solve(t.Context(), a, rule)
	got := flow.Read(a)
	if err != nil || len(got) != 0 || flow.Steps != 2 || len(flow.known) != 2 {
		t.Fatalf("unsupported cycle %v %v", got, err)
	}
	small := NewValueGraph(1)
	var limit *LimitError
	if err := small.Solve(t.Context(), a, rule); !errors.As(err, &limit) || limit.Resource != "TypeSteps" || len(small.known) != 0 {
		t.Fatalf("budget: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := flow.Solve(ctx, a, rule); !errors.Is(err, context.Canceled) {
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

// +case=Repeated reads of an already solved input preserve a single dependency, even without a type proof.
func TestValueDependenciesSurviveCacheHits(t *testing.T) {
	graph := NewValueGraph(10)
	input, root := ExpressionKey{Path: "lib"}, ExpressionKey{Path: "app"}
	rule := func(site ExpressionKey, read ReadType) (TypeSet, error) {
		if site == root {
			read(input)
			return read(input), nil
		}
		return nil, nil
	}
	for _, key := range []ExpressionKey{input, root} {
		if err := graph.Solve(t.Context(), key, rule); err != nil {
			t.Fatal(err)
		}
	}
	value, ok := graph.Lookup(root)
	if !ok || len(value.Types) != 0 || !slices.Equal(value.Inputs, []ExpressionKey{input}) {
		t.Fatal(value, ok)
	}
	if _, ok := graph.Lookup(ExpressionKey{Path: "unvisited"}); ok {
		t.Fatal("unvisited value became a fact")
	}
}

// +case=Cancellation in the last rule must not turn a tentative result into a cache hit.
// +link=component://docs/compiler.md#固定点求解
func TestValueGraphCancellationAtConvergence(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	root := ExpressionKey{Path: "main"}
	graph := NewValueGraph(10)
	err := graph.Solve(ctx, root, func(ExpressionKey, ReadType) (TypeSet, error) {
		cancel()
		return TypeSet{{Symbol: SymbolID{DeclarationRef("lib", 0)}, Confidence: Exact}}, nil
	})
	if _, known := graph.Lookup(root); known || !errors.Is(err, context.Canceled) {
		t.Fatal(known, err)
	}
}

// +case=The receiver supplies a weak seed, then its member proves a stronger
// type for the receiver. No unrelated expression runs a second time.
// +link=component://docs/compiler.md#固定点求解
func TestJointInferenceCycle(t *testing.T) {
	receiver, other := ExpressionKey{Path: "app"}, ExpressionKey{Path: "other"}
	key := MemberKey{Receiver: receiver, Selector: Span{Start: 3, End: 6}, Name: "run"}
	seed := Type{Symbol: SymbolID{DeclarationRef("lib", 0)}, Confidence: Speculative}
	values := NewValueGraph(32)
	selections := map[SourceLocation]Selection{}
	var lookups []Confidence
	unrelated := 0
	i := Inference{Values: &values, Selections: selections,
		Expression: func(site ExpressionKey, read ReadType, selectAt ReadMember) (TypeSet, error) {
			if site == other {
				unrelated++
				return nil, nil
			}
			read(other)
			t := seed
			if selected := selectAt(key); selected.Known {
				t.Confidence = selected.Members[0].Confidence
			}
			return TypeSet{t}, nil
		},
		Member: func(t Type, name string) ([]MethodTarget, error) {
			lookups = append(lookups, t.Confidence)
			return []MethodTarget{{BindingTarget: BindingTarget{Ref: DeclarationRef("lib", 1), Confidence: Exact}}}, nil
		},
	}
	if err := i.Solve(t.Context(), receiver); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(lookups, []Confidence{Speculative, Exact}) || unrelated != 1 || selections[key.site()].Receiver.Confidence != Exact || values.Read(receiver)[0].Confidence != Exact {
		t.Fatalf("lookups=%v unrelated=%d selection=%+v types=%v", lookups, unrelated, selections, values.Read(receiver))
	}
	steps := values.Steps
	if err := i.SolveMembers(t.Context(), []MemberKey{key}); err != nil || values.Steps != steps {
		t.Fatalf("repeated selector: %v, steps=%d want %d", err, values.Steps, steps)
	}
}

// +case=The last member candidate or cancellation can fail a solve after the
// receiver converged. Neither analysis may leave behind a cache entry.
// +link=component://docs/compiler.md#固定点求解
func TestJointInferenceAtomicity(t *testing.T) {
	key := MemberKey{Receiver: ExpressionKey{Path: "app"}, Selector: Span{End: 1}, Name: "m"}
	for _, cause := range []string{"budget", "cancel", "empty"} {
		t.Run(cause, func(t *testing.T) {
			values := NewValueGraph(4)
			selections := map[SourceLocation]Selection{}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			i := Inference{Values: &values, Selections: selections,
				Expression: func(ExpressionKey, ReadType, ReadMember) (TypeSet, error) {
					return TypeSet{{Symbol: SymbolID{DeclarationRef("lib", 0)}, Confidence: Exact}}, nil
				},
				Member: func(Type, string) ([]MethodTarget, error) {
					switch cause {
					case "budget":
						return []MethodTarget{{}}, nil
					case "cancel":
						cancel()
					}
					return nil, nil
				},
			}
			err := i.SolveMembers(ctx, []MemberKey{key, key})
			if cause == "empty" {
				if s := selections[key.site()]; err != nil || !s.Known || len(s.Members) != 0 {
					t.Fatalf("known absence: %v %+v", err, s)
				}
				return
			}
			var limit *LimitError
			if cause == "budget" && (!errors.As(err, &limit) || limit.Resource != "TypeSteps") || cause == "cancel" && !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if len(values.known) != 0 || len(selections) != 0 {
				t.Fatal("partial inference escaped")
			}
		})
	}
}

// +case=One composite receiver retains both branches. Failure on the second
// constituent publishes neither the receiver nor a partial selection.
// +link=component://docs/analysis.md#固定点求解
func TestCompoundInferenceBudget(t *testing.T) {
	key := MemberKey{Receiver: ExpressionKey{Path: "use"}, Selector: Span{Start: 1, End: 2}, Name: "value"}
	makeType := func(kind CompositionKind) Type {
		return Type{Compound: &Composition[Type]{Kind: kind, Parts: []Type{
			{Symbol: SymbolID{DeclarationRef("a", 0)}, Confidence: Exact},
			{Symbol: SymbolID{DeclarationRef("b", 0)}, Confidence: Exact},
		}}, Confidence: Constrained}
	}
	receiver := makeType(Union)
	if !receiver.SameType(makeType(Union)) || receiver.SameType(makeType(Intersection)) {
		t.Fatal("composition identity lost")
	}
	run := func(budget int) (ValueGraph, map[SourceLocation]Selection, error) {
		values := NewValueGraph(budget)
		selections := map[SourceLocation]Selection{}
		i := Inference{Values: &values, Selections: selections, Expression: func(ExpressionKey, ReadType, ReadMember) (TypeSet, error) { return TypeSet{receiver}, nil },
			Member: func(t Type, _ string) ([]MethodTarget, error) {
				return []MethodTarget{{BindingTarget: BindingTarget{Ref: t.Symbol.Anchor, Confidence: t.Confidence}}}, nil
			}}
		err := i.SolveMembers(t.Context(), []MemberKey{key})
		return values, selections, err
	}
	values, selected, err := run(0)
	if err != nil || len(values.Read(key.Receiver)) != 1 || len(selected[key.site()].Parts) != 2 {
		t.Fatalf("values=%v selections=%v err=%v", values, selected, err)
	}
	partial, selected, err := run(values.Steps - 1)
	var limit *LimitError
	if !errors.As(err, &limit) || limit.Resource != "TypeSteps" || len(partial.known) != 0 || len(selected) != 0 {
		t.Fatalf("partial publication: %v %v %v", partial, selected, err)
	}
}
