package flow

import (
	"context"
	"errors"
	"maps"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=The same detached switch can express implicit exits or fallthrough.
// Only direct dispatch has a tag guard. Default excludes every literal,
// including those later in source order.
// +link=component://docs/analysis.md#结构化控制流
func TestSwitchLowering(t *testing.T) {
	x := ir.FlowVariable{Name: "x"}
	tag := ir.Guard{Variable: x, Predicate: ir.Predicate{Kind: ir.LiteralMatch, Member: "tag"}}
	a, b, c := ir.Literal{Kind: "string", Value: "a"}, ir.Literal{Kind: "string", Value: "b"}, ir.Literal{Kind: "string", Value: "c"}
	load := func(i int) ir.FlowAccess {
		return ir.FlowAccess{Variable: x, Kind: ir.LoadName, Span: ir.Span{Start: i, End: i + 1}}
	}
	for _, fall := range []bool{false, true} {
		s := &ir.FlowSwitch{Tag: &tag, Site: load(1).Span, Cases: []ir.SwitchCase{
			{Default: true, Body: []ir.FlowAction{load(2), ir.FlowJump{Kind: ir.Throw}}},
			{Value: a, Fallthrough: true},
			{Value: b, Body: []ir.FlowAction{load(3)}, Fallthrough: fall},
			{Value: c, Body: []ir.FlowAction{load(4)}},
		}}
		facts := ir.Facts{StructuredFlow: ir.StructuredFlow{{Actions: []ir.FlowAction{load(1), s, load(5)}}}}
		scope := ir.NewBuildScope(map[string]ir.Facts{"src": facts}, "")
		g := ir.NewGraph(scope, ir.Limits{})
		paths := []string{"src"}
		if err := Lower(t.Context(), g, paths, 100); err != nil {
			t.Fatal(err)
		}
		cfg := g.Flow["src"]
		entry := cfg.Blocks[cfg.Entries[0]]
		if len(entry.Successors) != 3 || len(entry.Accesses) != 1 || tag.Values != nil || tag.Positive {
			t.Fatal(entry, tag)
		}
		if err := FindConditions(t.Context(), g, paths, 100); err != nil {
			t.Fatal(err)
		}
		check := func(i int, positive bool, values ir.LiteralSet) {
			t.Helper()
			cond := g.Conditions["src"][load(i).Span]
			if len(cond) != 1 || cond[0].Positive != positive || !maps.Equal(cond[0].Values, values) {
				t.Fatalf("fallthrough=%v load %d: got %v, want positive=%v %v", fall, i, cond, positive, values)
			}
		}
		all := ir.LiteralSet{a: {}, b: {}, c: {}}
		check(2, false, all)
		check(3, true, ir.LiteralSet{a: {}, b: {}})
		if fall {
			check(4, true, all)
		} else {
			check(4, true, ir.LiteralSet{c: {}})
		}
		check(5, true, all)
	}
}

// +case=Cancellation and an exhausted dispatch budget cannot publish
// a partial CFG. Retrying with the same facts rebuilds every edge.
// +link=component://docs/analysis.md#结构化控制流
func TestLoweringLimits(t *testing.T) {
	selector := &ir.FlowSwitch{Cases: []ir.SwitchCase{{Value: ir.Literal{Kind: "number", Value: "1"}}, {Default: true}}}
	f := ir.Facts{StructuredFlow: ir.StructuredFlow{{Actions: []ir.FlowAction{selector}}}}
	scope := ir.NewBuildScope(map[string]ir.Facts{"src": f}, "")
	paths := []string{"src"}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	g := ir.NewGraph(scope, ir.Limits{FlowSteps: 1})
	if err := Lower(ctx, g, paths, 100); !errors.Is(err, context.Canceled) || len(g.Flow) != 0 {
		t.Fatal(err, g.Flow)
	}
	var limit *ir.LimitError
	if err := Lower(t.Context(), g, paths, 100); !errors.As(err, &limit) || limit.Resource != "FlowSteps" || len(g.Flow) != 0 {
		t.Fatal(err, g.Flow)
	}
	g = ir.NewGraph(scope, ir.Limits{})
	if err := Lower(t.Context(), g, paths, 100); err != nil || len(g.Flow["src"].Blocks[0].Successors) != 2 {
		t.Fatal(err, g.Flow)
	}
}
