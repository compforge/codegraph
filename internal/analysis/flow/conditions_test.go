package flow

import (
	"context"
	"errors"
	"maps"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=Converged conditions belong to individual loads. Writes invalidate
// later reads without changing the snapshot at an earlier load.
func TestFlowConditions(t *testing.T) {
	var cfg ir.ControlFlow
	x := ir.FlowVariable{Name: "x"}
	guard := ir.Guard{Variable: x, Predicate: ir.Predicate{Kind: ir.Truthiness, Member: "ok"}}
	yes, no := cfg.Split(cfg.Entry(), ir.Span{}, &guard, true)
	load := func(at, pos int) { cfg.Access(at, x, ir.Span{Start: pos, End: pos + 1}, ir.LoadName) }
	load(yes, 1)
	load(no, 2)
	cfg.Access(yes, x, ir.Span{}, ir.StoreMember)
	load(yes, 3)
	load(cfg.Join(yes, no), 4)
	for _, tc := range []struct {
		name          string
		budget, limit int
		want          error
	}{
		{"complete", 100, 2, nil}, {"evidence", 100, 1, ir.ErrEvidenceLimit}, {"flow", 1, 2, &ir.LimitError{}}, {"cancel", 100, 2, context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.want == context.Canceled {
				cancel()
			}
			g := ir.NewGraph(ir.BuildScope{}, ir.Limits{FlowSteps: tc.budget})
			g.Flow["app"] = cfg
			err := FindConditions(ctx, g, []string{"app"}, tc.limit)
			if _, ok := tc.want.(*ir.LimitError); ok {
				var limit *ir.LimitError
				if !errors.As(err, &limit) || limit.Resource != "FlowSteps" {
					t.Fatalf("unexpected limit: %v", err)
				}
			} else if !errors.Is(err, tc.want) {
				t.Fatalf("got %v want %v", err, tc.want)
			}
			cond := g.Conditions["app"]
			if tc.want != nil {
				if cond != nil || g.ProofCount() != 0 {
					t.Fatal("published partial conditions")
				}
				return
			}
			left, right := cond[ir.Span{Start: 1, End: 2}], cond[ir.Span{Start: 2, End: 3}]
			if len(cond) != 2 || len(left) != 2 || len(right) != 1 ||
				left[0].Kind != ir.RuntimeCheck || left[0].Path != "ok" || left[0].Kinds != ir.MayBePresent ||
				left[1].Kind != ir.Truthiness || !left[1].Positive || right[0].Positive || g.ProofCount() != 2 {
				t.Fatalf("conditions: %+v", cond)
			}
		})
	}
}

// +case=Joining literal alternatives weakens the fact once. Revisiting
// a loop edge preserves the fixed point and every earlier snapshot.
// +link=component://docs/analysis.md#控制流与类型收窄
func TestLiteralMatchJoin(t *testing.T) {
	x := ir.FlowVariable{Name: "x"}
	match := func(value string) ir.Predicate {
		return ir.Predicate{Kind: ir.LiteralMatch, Positive: true, Member: "kind", Values: ir.LiteralSet{{Kind: "string", Value: value}: {}}}
	}
	a, b := match("a"), match("b")
	left, right := conditionState{x: {facts: ir.FlowCondition{a}}}, conditionState{x: {facts: ir.FlowCondition{b}}}
	g := ir.NewGraph(ir.BuildScope{}, ir.Limits{FlowSteps: 100})
	changed, err := left.join(right, g)
	if err != nil || !changed || len(left[x].facts) != 1 || len(left[x].facts[0].Values) != 2 || len(a.Values) != 1 || len(b.Values) != 1 {
		t.Fatal(left, right, changed, err)
	}
	changed, err = left.join(right, g)
	if err != nil || changed {
		t.Fatal("unstable join", left, err)
	}
	before := left[x].facts
	if err := left.assume(&ir.Guard{Variable: x, Predicate: a}, g); err != nil || !maps.Equal(left[x].facts[0].Values, a.Values) || len(before[0].Values) != 2 {
		t.Fatal("unexpected refinement", left, before, err)
	}
	limited := ir.NewGraph(ir.BuildScope{}, ir.Limits{FlowSteps: 2})
	_, err = left.join(right, limited)
	var limit *ir.LimitError
	if !errors.As(err, &limit) || limit.Resource != "FlowSteps" || !maps.Equal(left[x].facts[0].Values, a.Values) {
		t.Fatal("unbudgeted join", left, err)
	}
}

// +case=Consecutive exclusions accumulate, a join keeps their common
// proof, and revisiting the same edge leaves the fixed point unchanged.
// +link=component://docs/analysis.md#空值收窄
func TestNullishConditionJoin(t *testing.T) {
	x := ir.FlowVariable{Name: "x"}
	g := ir.NewGraph(ir.BuildScope{}, ir.Limits{FlowSteps: 100})
	assume := func(state conditionState, excluded ir.RuntimeKinds) {
		t.Helper()
		guard := ir.Guard{Variable: x, Predicate: ir.Predicate{Kind: ir.RuntimeCheck, Kinds: excluded}}
		if err := state.assume(&guard, g); err != nil {
			t.Fatal(err)
		}
	}
	left, right := conditionState{}, conditionState{}
	assume(left, ir.MayBeNull)
	before := left[x].facts
	assume(left, ir.MayBeUndefined)
	assume(right, ir.MayBeUndefined)
	if before[0].Kinds != ir.MayBePresent|ir.MayBeUndefined || len(left[x].facts) != 1 || left[x].facts[0].Kinds != ir.MayBePresent {
		t.Fatal(before, left)
	}
	for _, want := range []bool{true, false} {
		changed, err := left.join(right, g)
		if err != nil || changed != want || len(left[x].facts) != 1 || left[x].facts[0].Kinds != ir.MayBePresent|ir.MayBeNull {
			t.Fatal(changed, err, left)
		}
	}
	changed, err := left.join(conditionState{x: {facts: before}}, g)
	if err != nil || !changed || len(left) != 0 {
		t.Fatal(changed, err, left)
	}
}

// +case=A guard in one function does not make independent bodies inputs
// to condition solving. Other analyses still see every entry.
// +link=component://docs/analysis.md#空值收窄
func TestNullishConditionEntries(t *testing.T) {
	x := ir.FlowVariable{Name: "value"}
	var cfg ir.ControlFlow
	addPlain := func() {
		at := cfg.Entry()
		for i := 0; i < 50; i++ {
			at = cfg.Next(at)
		}
	}
	addPlain()
	guard := ir.Guard{Variable: x, Predicate: ir.Predicate{Kind: ir.Truthiness}}
	yes, _ := cfg.Split(cfg.Entry(), ir.Span{}, &guard, true)
	site := ir.Span{Start: 1, End: 2}
	cfg.Access(yes, x, site, ir.LoadName)
	addPlain()
	g := ir.NewGraph(ir.BuildScope{}, ir.Limits{FlowSteps: 20})
	g.Flow["app"] = cfg
	if err := FindConditions(t.Context(), g, []string{"app"}, 10); err != nil {
		t.Fatal(err)
	}
	conditions := g.Conditions["app"][site]
	if len(conditions) != 1 || conditions[0].Kinds != ir.MayBePresent || len(g.Flow["app"].Entries) != 3 {
		t.Fatal(conditions, g.Flow["app"].Entries)
	}
}

// +case=A write through a possible alias invalidates member predicates
// without erasing guards on the binding or another object.
// +link=component://docs/analysis.md#成员值流
func TestAliasInvalidation(t *testing.T) {
	x, y, z := ir.FlowVariable{Name: "x"}, ir.FlowVariable{Name: "y"}, ir.FlowVariable{Name: "z"}
	group := &ir.ReceiverGroup{Aliased: true}
	groups := map[ir.FlowVariable]*ir.ReceiverGroup{x: group, y: group}
	env := conditionState{
		x: {facts: ir.FlowCondition{{Kind: ir.Truthiness, Member: "row"}, {Kind: ir.Truthiness}}},
		z: {facts: ir.FlowCondition{{Kind: ir.Truthiness, Path: "row"}}},
	}
	transfer := conditionTransfer{members: ir.MemberFlow{Groups: groups}}
	if err := transfer.apply(env, ir.BasicBlock{Accesses: []ir.FlowAccess{{Kind: ir.StoreMember, Variable: y}}}, nil); err != nil {
		t.Fatal(err)
	}
	if len(env[x].facts) != 1 || env[x].facts[0].Member != "" || len(env[z].facts) != 1 {
		t.Fatalf("remaining guards: %+v", env)
	}
}

// +case=An instantiated argument write invalidates the matching guard
// through an alias, including paths that revisit the same property.
// +link=component://docs/analysis.md#控制流与类型收窄
func TestMemberConditionPaths(t *testing.T) {
	x, y := ir.FlowVariable{Name: "x"}, ir.FlowVariable{Name: "y"}
	site := ir.Span{Start: 10, End: 12}
	group := &ir.ReceiverGroup{Aliased: true}
	members := ir.MemberFlow{
		Groups:  map[ir.FlowVariable]*ir.ReceiverGroup{x: group, y: group},
		Effects: map[ir.Span]ir.MemberWrite{site: {Name: "current"}},
	}
	keep := ir.Predicate{Kind: ir.LiteralMatch, Path: "previous.currentItem", Member: "kind"}
	env := conditionState{x: {facts: ir.FlowCondition{
		{Kind: ir.RuntimeCheck, Path: "current"},
		{Kind: ir.LiteralMatch, Path: "next.current", Member: "kind"},
		{Kind: ir.PropertyPresence, Path: "next", Member: "current"},
		keep,
	}}}
	block := ir.BasicBlock{Accesses: []ir.FlowAccess{{Kind: ir.StoreMember, Variable: y, Span: site}}}
	transfer := conditionTransfer{members: members}
	if err := transfer.apply(env, block, nil); err != nil {
		t.Fatal(err)
	}
	if got := env[x].facts; len(got) != 1 || got[0].Path != keep.Path {
		t.Fatalf("remaining guards: %+v", got)
	}
}

// +case=A stored test is dormant until a branch uses the alias. Both
// signs refer to the original subject and never mutate the file facts.
// +link=component://docs/analysis.md#控制流与类型收窄
func TestConditionAlias(t *testing.T) {
	var cfg ir.ControlFlow
	item, flag := ir.FlowVariable{Name: "item"}, ir.FlowVariable{Name: "missing"}
	site := func(i int) ir.Span { return ir.Span{Start: i, End: i + 1} }
	at := cfg.Entry()
	cfg.Access(at, item, site(1), ir.LoadName)
	cfg.Access(at, flag, site(2), ir.StoreName)
	cfg.Access(at, item, site(3), ir.LoadName)
	test := ir.Guard{Variable: flag, Predicate: ir.Predicate{Kind: ir.Truthiness}}
	yes, no := cfg.Split(at, site(4), &test, true)
	cfg.Access(yes, item, site(5), ir.LoadName)
	cfg.Access(no, item, site(6), ir.LoadName)
	cfg.Access(cfg.Join(yes, no), item, site(7), ir.LoadName)
	alias := &ir.Guard{Variable: item, Predicate: ir.Predicate{Kind: ir.PropertyPresence, Member: "id"}}
	store := ir.FlowAccess{Kind: ir.StoreName, Variable: flag, Span: site(2)}
	values := &ir.ValueFlow{ConditionAliases: map[ir.FlowAccess]*ir.Guard{store: alias}}
	scope := ir.NewBuildScope(map[string]ir.Facts{"app": {Values: values}}, "")
	g := ir.NewGraph(scope, ir.Limits{FlowSteps: 100})
	g.Flow["app"] = cfg
	if err := FindConditions(t.Context(), g, []string{"app"}, 2); err != nil {
		t.Fatal(err)
	}
	got := g.Conditions["app"]
	if len(got) != 2 || len(got[site(5)]) != 1 || len(got[site(6)]) != 1 ||
		got[site(5)][0].Positive || !got[site(6)][0].Positive || got[site(6)][0].Member != "id" || alias.Positive {
		t.Fatal(got, alias)
	}
	limited := ir.NewGraph(scope, ir.Limits{FlowSteps: 1})
	limited.Flow["app"] = cfg
	var limit *ir.LimitError
	if err := FindConditions(t.Context(), limited, []string{"app"}, 2); !errors.As(err, &limit) || limited.ProofCount() != 0 {
		t.Fatal(err, limited.ProofCount())
	}
}
