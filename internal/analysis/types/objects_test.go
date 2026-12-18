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
