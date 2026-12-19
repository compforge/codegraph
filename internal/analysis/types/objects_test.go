package types

import (
	"errors"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=Each layer spreads its predecessor twice. A missing property
// costs two reads per layer and exhausted work never yields a result.
// +link=component://docs/analysis.md#对象字面量
func TestObjectSpreadBudget(t *testing.T) {
	const depth = 20
	site := func(level int) ir.ExpressionKey {
		return ir.ExpressionKey{Path: "objects", Span: ir.Span{Start: level, End: level + 1}}
	}
	input := ir.Type{Structural: site(depth), Confidence: ir.Constrained}
	run := func(limit int) (ir.Selection, error) {
		budget := ir.NewValueGraph(limit)
		lookup := ObjectLookup{
			Projection: Projection{Charge: budget.Charge, Read: func(key ir.ExpressionKey) (ir.Type, error) {
				return ir.Type{Structural: key, Confidence: ir.Constrained}, nil
			}},
			Literal: func(key ir.ExpressionKey) (ir.ObjectLiteral, bool) {
				if key.Start == 0 {
					return ir.ObjectLiteral{}, true
				}
				prev := site(key.Start - 1).Span
				return ir.ObjectLiteral{Spreads: []ir.Span{prev, prev}}, true
			},
		}
		return lookup.Select(input, "missing")
	}
	if s, err := run(2 * depth); err != nil || !s.Known || s.HasResult() {
		t.Fatal(s, err)
	}
	var limit *ir.LimitError
	if s, err := run(2*depth - 1); !errors.As(err, &limit) || limit.Resource != "TypeSteps" || s.Known {
		t.Fatal(s, err)
	}
}

// +case=An excluded field proves absence without demanding the source.
// +link=component://docs/analysis.md#解构与剩余绑定
func TestObjectRestBudget(t *testing.T) {
	input := ir.Type{Structural: ir.ExpressionKey{Path: "app", Span: ir.Span{Start: 2, End: 3}}}
	budget := ir.NewValueGraph(2)
	lookup := ObjectLookup{
		Projection: Projection{Charge: budget.Charge, Read: func(ir.ExpressionKey) (ir.Type, error) {
			t.Fatal("read excluded source")
			return ir.Type{}, nil
		}},
		Literal: func(ir.ExpressionKey) (ir.ObjectLiteral, bool) {
			return ir.ObjectLiteral{Filter: &ir.MemberFilter{Names: []string{"key", "item"}}, Spreads: []ir.Span{{Start: 1, End: 2}}}, true
		},
	}
	if s, err := lookup.Select(input, "item"); err != nil || !s.Known || s.HasResult() {
		t.Fatal(s, err)
	}
	var limit *ir.LimitError
	if s, err := lookup.Select(input, "item"); !errors.As(err, &limit) || limit.Resource != "TypeSteps" || s.Known {
		t.Fatal(s, err)
	}
}

// +case=Filtering the outer value preserves array element alternatives
// and fails atomically when there is no budget to visit every branch.
// +link=component://docs/analysis.md#对象字面量
func TestOptionalPropertyProjection(t *testing.T) {
	value := ir.Type{Intrinsic: ir.String, Confidence: ir.Exact}
	absent := ir.Type{Intrinsic: ir.Undefined, Confidence: ir.Constrained}
	item := Join([]ir.Type{value, absent})
	array := ArrayOf(item)
	input := Join([]ir.Type{array, absent})
	for _, limit := range []int{1, 2} {
		budget := ir.NewValueGraph(limit)
		p := Projection{Charge: budget.Charge}
		got, err := p.NonNullable(input)
		if limit == 1 {
			var exhausted *ir.LimitError
			if !errors.As(err, &exhausted) || exhausted.Resource != "TypeSteps" || got.Known() {
				t.Fatal(got, err)
			}
		} else if err != nil || !got.SameType(array) || !ArrayElement(got).SameType(item) || got.Confidence != ir.Constrained {
			t.Fatal(got, err)
		}
	}
}
