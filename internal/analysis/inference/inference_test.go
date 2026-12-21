package inference

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=An independent seed can reach both sides of a cycle. Repeated proofs neither duplicate nor promote a candidate.
func TestValueGraphFixedPoint(t *testing.T) {
	a, b, c := ir.ExpressionKey{Path: "a"}, ir.ExpressionKey{Path: "b"}, ir.ExpressionKey{Path: "c"}
	x, y := ir.SymbolID{Anchor: ir.DeclarationRef("lib", 0)}, ir.SymbolID{Anchor: ir.DeclarationRef("lib", 1)}
	flow := ir.NewValueGraph(100)
	rule := func(e ir.ExpressionKey, read ReadType) (ir.TypeSet, error) {
		switch e {
		case a:
			return append(ir.TypeSet{{Symbol: x, Confidence: ir.Speculative}}, read(b)...), nil
		case b:
			set := append(ir.TypeSet(nil), read(a)...)
			return append(set, read(c)...), nil
		default:
			return ir.TypeSet{{Symbol: x, Confidence: ir.Constrained}, {Symbol: y, Confidence: ir.Exact}}, nil
		}
	}
	err := Solve(t.Context(), &flow, a, rule)
	got := flow.Read(a)
	if err != nil || len(got) != 2 || got[0].Symbol != x || got[0].Confidence != ir.Constrained || got[1].Symbol != y {
		t.Fatalf("fixed point %+v: %v", got, err)
	}
	steps := flow.Steps
	err = Solve(t.Context(), &flow, b, rule)
	other := flow.Read(b)
	if err != nil || flow.Steps != steps || len(other) != 2 || other[0].Confidence != ir.Constrained {
		t.Fatalf("cached %+v: %v", other, err)
	}
}

func TestUnknownCycleAndAtomicTypeBudget(t *testing.T) {
	a, b := ir.ExpressionKey{Path: "a"}, ir.ExpressionKey{Path: "b"}
	rule := func(e ir.ExpressionKey, read ReadType) (ir.TypeSet, error) {
		if e == a {
			return read(b), nil
		}
		return read(a), nil
	}
	flow := ir.NewValueGraph(2)
	err := Solve(t.Context(), &flow, a, rule)
	got := flow.Read(a)
	if err != nil || len(got) != 0 || flow.Steps != 2 || flow.Len() != 2 {
		t.Fatalf("unsupported cycle %v %v", got, err)
	}
	small := ir.NewValueGraph(1)
	var limit *ir.LimitError
	if err := Solve(t.Context(), &small, a, rule); !errors.As(err, &limit) || limit.Resource != "TypeSteps" || small.Len() != 0 {
		t.Fatalf("budget: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Solve(ctx, &flow, a, rule); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

// +case=Applications of the same interface in different files can carry different type arguments at identical offsets.
func TestTypeSetKeepsApplicationSites(t *testing.T) {
	task := ir.Type{Symbol: ir.SymbolID{Anchor: ir.DeclarationRef("api", 0)}, TypeReference: ir.TypeReference{Application: ir.SourceLocation{Path: "one"}}, Confidence: ir.Constrained}
	other := task
	other.Application.Path = "two"
	var set ir.TypeSet
	if !set.Merge(task) || !set.Merge(other) || set.Merge(task) || len(set) != 2 {
		t.Fatalf("unexpected type applications: %+v", set)
	}
}

// +case=Filters are part of the inferred type. Repeated extraction of a restriction must not create an extra candidate.
func TestTypeSetKeepsMemberFilters(t *testing.T) {
	var set ir.TypeSet
	with := func(include bool, name string) ir.Type {
		return ir.Type{Symbol: ir.SymbolID{Anchor: ir.DeclarationRef("api", 0)}, MemberRules: ir.MemberRules{Filters: []ir.MemberFilter{{Include: include, Names: []string{name}}}}, Confidence: ir.Constrained}
	}
	if !set.Merge(with(true, "run")) || set.Merge(with(true, "run")) || !set.Merge(with(false, "run")) || !set.Merge(with(true, "stop")) || len(set) != 3 {
		t.Fatalf("unexpected member filters: %+v", set)
	}
}

// +case=Repeated reads of an already solved input preserve a single dependency, even without a type proof.
func TestValueDependenciesSurviveCacheHits(t *testing.T) {
	graph := ir.NewValueGraph(10)
	input, root := ir.ExpressionKey{Path: "lib"}, ir.ExpressionKey{Path: "app"}
	rule := func(site ir.ExpressionKey, read ReadType) (ir.TypeSet, error) {
		if site == root {
			read(input)
			return read(input), nil
		}
		return nil, nil
	}
	for _, key := range []ir.ExpressionKey{input, root} {
		if err := Solve(t.Context(), &graph, key, rule); err != nil {
			t.Fatal(err)
		}
	}
	value, ok := graph.Lookup(root)
	if !ok || len(value.Types) != 0 || !slices.Equal(value.Inputs, []ir.ExpressionKey{input}) {
		t.Fatal(value, ok)
	}
	if _, ok := graph.Lookup(ir.ExpressionKey{Path: "unvisited"}); ok {
		t.Fatal("unvisited value became a fact")
	}
}

// +case=Cancellation in the last rule must not turn a tentative result into a cache hit.
// +link=component://docs/compiler.md#固定点求解
func TestValueGraphCancellationAtConvergence(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	root := ir.ExpressionKey{Path: "main"}
	graph := ir.NewValueGraph(10)
	err := Solve(ctx, &graph, root, func(ir.ExpressionKey, ReadType) (ir.TypeSet, error) {
		cancel()
		return ir.TypeSet{{Symbol: ir.SymbolID{Anchor: ir.DeclarationRef("lib", 0)}, Confidence: ir.Exact}}, nil
	})
	if _, known := graph.Lookup(root); known || !errors.Is(err, context.Canceled) {
		t.Fatal(known, err)
	}
}

// +case=The receiver supplies a weak seed, then its member proves a stronger
// type for the receiver. No unrelated expression runs a second time.
// +link=component://docs/compiler.md#固定点求解
func TestJointInferenceCycle(t *testing.T) {
	receiver, other := ir.ExpressionKey{Path: "app"}, ir.ExpressionKey{Path: "other"}
	key := MemberKey{Receiver: receiver, Selector: ir.Span{Start: 3, End: 6}, Name: "run"}
	seed := ir.Type{Symbol: ir.SymbolID{Anchor: ir.DeclarationRef("lib", 0)}, Confidence: ir.Speculative}
	values := ir.NewValueGraph(32)
	selections := map[ir.SourceLocation]ir.Selection{}
	var lookups []ir.Confidence
	unrelated := 0
	i := Analysis{Values: &values, Selections: selections,
		Expression: func(site ir.ExpressionKey, read ReadType, selectAt ReadMember) (ir.TypeSet, error) {
			if site == other {
				unrelated++
				return nil, nil
			}
			read(other)
			t := seed
			if selected := selectAt(key); selected.Known {
				t.Confidence = selected.Members[0].Confidence
			}
			return ir.TypeSet{t}, nil
		},
		Member: func(t ir.Type, name string, _ ReadType) (ir.Selection, error) {
			lookups = append(lookups, t.Confidence)
			return ir.Selection{Receiver: t, Known: true, Members: []ir.MethodTarget{{BindingTarget: ir.BindingTarget{Ref: ir.DeclarationRef("lib", 1), Confidence: ir.Exact}}}}, nil
		},
	}
	if err := i.Solve(t.Context(), receiver); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(lookups, []ir.Confidence{ir.Speculative, ir.Exact}) || unrelated != 1 || selections[key.site()].Receiver.Confidence != ir.Exact || values.Read(receiver)[0].Confidence != ir.Exact {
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
	key := MemberKey{Receiver: ir.ExpressionKey{Path: "app"}, Selector: ir.Span{End: 1}, Name: "m"}
	for _, cause := range []string{"budget", "cancel", "empty"} {
		t.Run(cause, func(t *testing.T) {
			values := ir.NewValueGraph(4)
			selections := map[ir.SourceLocation]ir.Selection{}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			i := Analysis{Values: &values, Selections: selections,
				Expression: func(ir.ExpressionKey, ReadType, ReadMember) (ir.TypeSet, error) {
					return ir.TypeSet{{Symbol: ir.SymbolID{Anchor: ir.DeclarationRef("lib", 0)}, Confidence: ir.Exact}}, nil
				},
				Member: func(t ir.Type, _ string, _ ReadType) (ir.Selection, error) {
					switch cause {
					case "budget":
						return ir.Selection{Receiver: t, Known: true, Members: []ir.MethodTarget{{}}}, nil
					case "cancel":
						cancel()
					}
					return ir.Selection{Receiver: t, Known: true}, nil
				},
			}
			err := i.SolveMembers(ctx, []MemberKey{key, key})
			if cause == "empty" {
				if s := selections[key.site()]; err != nil || !s.Known || len(s.Members) != 0 {
					t.Fatalf("known absence: %v %+v", err, s)
				}
				return
			}
			var limit *ir.LimitError
			if cause == "budget" && (!errors.As(err, &limit) || limit.Resource != "TypeSteps") || cause == "cancel" && !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if values.Len() != 0 || len(selections) != 0 {
				t.Fatal("partial inference escaped")
			}
		})
	}
}

// +case=One composite receiver retains both branches. Failure on the second
// constituent publishes neither the receiver nor a partial selection.
// +link=component://docs/analysis.md#固定点求解
func TestCompoundInferenceBudget(t *testing.T) {
	key := MemberKey{Receiver: ir.ExpressionKey{Path: "use"}, Selector: ir.Span{Start: 1, End: 2}, Name: "value"}
	makeType := func(kind ir.CompositionKind) ir.Type {
		return ir.Type{Compound: &ir.Composition[ir.Type]{Kind: kind, Parts: []ir.Type{
			{Symbol: ir.SymbolID{Anchor: ir.DeclarationRef("a", 0)}, Confidence: ir.Exact},
			{Symbol: ir.SymbolID{Anchor: ir.DeclarationRef("b", 0)}, Confidence: ir.Exact},
		}}, Confidence: ir.Constrained}
	}
	receiver := makeType(ir.Union)
	if !receiver.SameType(makeType(ir.Union)) || receiver.SameType(makeType(ir.Intersection)) {
		t.Fatal("composition identity lost")
	}
	run := func(budget int) (ir.ValueGraph, map[ir.SourceLocation]ir.Selection, error) {
		values := ir.NewValueGraph(budget)
		selections := map[ir.SourceLocation]ir.Selection{}
		i := Analysis{Values: &values, Selections: selections, Expression: func(ir.ExpressionKey, ReadType, ReadMember) (ir.TypeSet, error) {
			return ir.TypeSet{receiver}, nil
		},
			Member: func(t ir.Type, _ string, _ ReadType) (ir.Selection, error) {
				return ir.Selection{Receiver: t, Known: true, Members: []ir.MethodTarget{{BindingTarget: ir.BindingTarget{Ref: t.Symbol.Anchor, Confidence: t.Confidence}}}}, nil
			}}
		err := i.SolveMembers(t.Context(), []MemberKey{key})
		return values, selections, err
	}
	values, selected, err := run(0)
	if err != nil || len(values.Read(key.Receiver)) != 1 || len(selected[key.site()].Parts) != 2 {
		t.Fatalf("values=%v selections=%v err=%v", values, selected, err)
	}
	partial, selected, err := run(values.Steps - 1)
	var limit *ir.LimitError
	if !errors.As(err, &limit) || limit.Resource != "TypeSteps" || partial.Len() != 0 || len(selected) != 0 {
		t.Fatalf("partial publication: %v %v %v", partial, selected, err)
	}
}

// +case=Repeated reads of a large array retain each input once and in source order.
// A budget failure leaves both the array and its individual operands unpublished.
// +link=component://docs/analysis.md#数组元素类型
func TestArrayDependencies(t *testing.T) {
	root := ir.ExpressionKey{Path: "app.ts"}
	var inputs []ir.ExpressionKey
	for i := 1; i <= 64; i++ {
		inputs = append(inputs, ir.ExpressionKey{Path: root.Path, Span: ir.Span{Start: i, End: i + 1}})
	}
	rule := func(key ir.ExpressionKey, read ReadType) (ir.TypeSet, error) {
		if key != root {
			return ir.TypeSet{{Intrinsic: ir.Number, Confidence: ir.Exact}}, nil
		}
		for _, input := range inputs {
			read(input)
		}
		return read(inputs[0]), nil
	}
	g := ir.NewValueGraph(0)
	if err := Solve(t.Context(), &g, root, rule); err != nil {
		t.Fatal(err)
	}
	if v, ok := g.Lookup(root); !ok || !slices.Equal(v.Inputs, inputs) || len(v.Types) != 1 {
		t.Fatal(v)
	}
	limited := ir.NewValueGraph(g.Steps - 1)
	var limit *ir.LimitError
	if err := Solve(t.Context(), &limited, root, rule); !errors.As(err, &limit) || limit.Resource != "TypeSteps" || limited.Len() != 0 {
		t.Fatal(err, limited.Len())
	}
}

// +case=Prefer independently resolved elements. Once only the container
// survives, resume its readers without letting the cycle refine itself.
// +link=component://docs/analysis.md#数组元素类型
func TestOuterTypeAfterConvergence(t *testing.T) {
	root, list, item := ir.ExpressionKey{Path: "root"}, ir.ExpressionKey{Path: "list"}, ir.ExpressionKey{Path: "item"}
	array := ir.Type{Intrinsic: ir.Unknown, Layers: []ir.TypeLayer{ir.ArrayLayer}, Confidence: ir.Constrained}
	run := func(cycle bool, limit int) (ir.ValueGraph, error) {
		values := ir.NewValueGraph(limit)
		analysis := Analysis{Values: &values,
			Expression: func(key ir.ExpressionKey, read ReadType, _ ReadMember) (ir.TypeSet, error) {
				switch key {
				case root:
					return read(list), nil
				case list:
					if len(read(item)) == 0 {
						return nil, nil
					}
					precise := array
					precise.Intrinsic = ir.String
					return ir.TypeSet{precise}, nil
				default:
					if cycle && len(read(root)) == 0 {
						return nil, nil
					}
					return ir.TypeSet{{Intrinsic: ir.String, Confidence: ir.Exact}}, nil
				}
			},
			OuterType: func(key ir.ExpressionKey, _ ReadMember) ir.TypeSet {
				if key == list {
					return ir.TypeSet{array}
				}
				return nil
			},
		}
		err := analysis.Solve(t.Context(), root)
		return values, err
	}
	for _, cycle := range []bool{false, true} {
		want := array
		if !cycle {
			want.Intrinsic = ir.String
		}
		values, err := run(cycle, 100)
		got := values.Read(root)
		if err != nil || len(got) != 1 || !got[0].SameType(want) {
			t.Fatalf("cycle %v: %+v, %v", cycle, got, err)
		}
		fact, _ := values.Lookup(list)
		if !slices.Equal(fact.Inputs, []ir.ExpressionKey{item}) {
			t.Fatalf("list inputs: %v", fact.Inputs)
		}
		small, err := run(cycle, values.Steps-1)
		var limit *ir.LimitError
		if !errors.As(err, &limit) || small.Len() != 0 {
			t.Fatalf("partial result: %d, %v", small.Len(), err)
		}
	}
}
