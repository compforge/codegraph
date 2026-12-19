package types

import (
	"errors"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=Both operands participate in cycle detection and the same budget.
// A failed comparison must leave the shared input reusable by another query.
// +link=component://docs/analysis.md#联合类型筛选
func TestUnionFilteringEvaluation(t *testing.T) {
	key := ir.Type{Intrinsic: ir.String, Literal: &ir.Literal{Kind: "string", Value: "key"}, Confidence: ir.Exact}
	n := ir.Type{Intrinsic: ir.Number, Confidence: ir.Exact}
	source := Compose(ir.Union, []ir.Type{key, n})
	target := ir.Type{Intrinsic: ir.String, Confidence: ir.Speculative}
	expr := ir.Type{TypeReference: ir.TypeReference{Application: ir.SourceLocation{Path: "alias"}}, Confidence: ir.Exact}
	resolve := func(branch ir.TypeBranch, input, pattern ir.Type, budget int) (ir.Type, error) {
		expr.Expression = &ir.TypeExpression{Operator: ir.ConditionalType, Distributive: true, WhenTrue: branch, WhenFalse: ir.NeverBranch}
		if branch == ir.NeverBranch {
			expr.Expression.WhenFalse = ir.InputBranch
		}
		limit := ir.NewValueGraph(budget)
		e := Evaluation{Projection: Projection{Charge: limit.Charge, Read: func(k ir.ExpressionKey) (ir.Type, error) {
			if k.Slot == 0 {
				return input, nil
			}
			return pattern, nil
		}}}
		return e.Resolve(expr)
	}
	var exceeded *ir.LimitError
	if got, err := resolve(ir.InputBranch, source, target, 6); got.Known() || !errors.As(err, &exceeded) {
		t.Fatal(got, err)
	}
	for op, want := range map[ir.TypeBranch]ir.Type{ir.InputBranch: key, ir.NeverBranch: n} {
		got, err := resolve(op, source, target, 32)
		if err != nil || !got.SameType(want) || got.Confidence != ir.Speculative {
			t.Fatal(got, err)
		}
		cycle := expr
		if got, err := resolve(op, source, cycle, 32); err != nil || got.Known() {
			t.Fatal(got, err)
		}
		nullable := source
		nullable.Nullable = true
		product := Compose(ir.Intersection, []ir.Type{source, source})
		unknown := Compose(ir.Union, []ir.Type{key, {Parameter: ir.TypeParameter{Owner: ir.SourceLocation{Path: "T"}}}})
		if got, err := resolve(op, nullable, target, 32); err != nil || got.Known() {
			t.Fatal(got, err)
		}
		if got, err := resolve(op, product, target, 128); err != nil || !got.SameType(want) {
			t.Fatal(got, err)
		}
		got, err = resolve(op, unknown, target, 64)
		if err != nil || !got.Known() {
			t.Fatal(got, err)
		}
		if op == ir.InputBranch {
			if got.Compound == nil || len(got.Compound.Parts) != 2 || !got.Compound.Parts[0].SameType(key) || got.Compound.Parts[1].Expression == nil {
				t.Fatal("expected the matched key and a pending alternative", got)
			}
		} else if got.Expression == nil {
			t.Fatal("only the pending alternative should remain", got)
		}
		frames := ir.TypeMapper{{Owner: ir.SourceLocation{Path: "T"}, TypeReference: ir.TypeReference{Operands: []ir.Type{n}}}}
		limit := ir.NewValueGraph(128)
		bound, err := Substitute(got, frames, nil, limit.Charge)
		if err != nil {
			t.Fatal(err)
		}
		e := Evaluation{Projection: Projection{Charge: limit.Charge, Read: func(k ir.ExpressionKey) (ir.Type, error) {
			if k.Slot != 1 {
				t.Fatal(k)
			}
			return target, nil
		}}}
		if got, err = e.Resolve(bound); err != nil || !got.SameType(want) {
			t.Fatal(got, err)
		}
	}
	if !source.SameType(Compose(ir.Union, []ir.Type{key, n})) {
		t.Fatal("filtering mutated the source")
	}
}
