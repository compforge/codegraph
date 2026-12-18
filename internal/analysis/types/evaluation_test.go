package types

import (
	"errors"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=A deferred operation survives substitution. The application
// determines which type argument is read. The template stays reusable.
// +link=component://docs/analysis.md#类型求值
func TestTypeEvaluationSubstitution(t *testing.T) {
	owner := ir.SourceLocation{Path: "model"}
	operator := ir.SourceLocation{Path: "definition"}
	template := ir.Type{Expression: &ir.TypeExpression{Operator: ir.NumericIndexType}, TypeReference: ir.TypeReference{Application: operator}, Confidence: ir.Exact}
	param := ir.Type{Parameter: ir.TypeParameter{Owner: owner}, Confidence: ir.Constrained}
	for _, path := range []string{"one", "two"} {
		limit := ir.NewValueGraph(32)
		argument := ir.SourceLocation{Path: path}
		item := ir.Type{Symbol: ir.SymbolID{Anchor: ir.DeclarationRef(path, 0)}, Confidence: ir.Speculative}
		reads := 0
		read := func(key ir.ExpressionKey) (ir.Type, error) {
			if key.Role != ir.TypeArgument || key.Slot != 0 {
				t.Fatal(key)
			}
			reads++
			switch key.Path {
			case operator.Path:
				return param, nil
			case path:
				return ArrayOf(item), nil
			default:
				t.Fatal(key)
			}
			return ir.Type{}, nil
		}
		bound, err := Substitute(template, ir.TypeMapper{{Owner: owner, TypeReference: ir.TypeReference{Application: argument}}}, read, limit.Charge)
		if err != nil || bound.SameType(template) || reads != 0 {
			t.Fatal(bound, err, reads)
		}
		evaluator := Evaluation{Projection: Projection{Read: read, Charge: limit.Charge}}
		value, err := evaluator.Resolve(bound)
		if err != nil || !value.SameType(item) || value.Confidence != ir.Speculative || reads != 2 {
			t.Fatal(value, err, reads)
		}
		if len(template.Bindings) != 0 || template.Expression == nil {
			t.Fatal("specialized the shared template")
		}
	}
}

// +case=A cycle or a missing fact cannot yield a partial projection.
// An exhausted budget still reports an error when the operand becomes known.
// +link=component://docs/analysis.md#类型求值
func TestTypeEvaluationBudget(t *testing.T) {
	site := ir.SourceLocation{Path: "alias"}
	expr := ir.Type{Expression: &ir.TypeExpression{Operator: ir.NonNullableType}, TypeReference: ir.TypeReference{Application: site}, Confidence: ir.Exact}
	input := expr
	budget := ir.NewValueGraph(2)
	evaluator := Evaluation{Projection: Projection{Read: func(ir.ExpressionKey) (ir.Type, error) { return input, nil }, Charge: budget.Charge}}
	if value, err := evaluator.Resolve(expr); err != nil || value.Known() {
		t.Fatal(value, err)
	}
	input = ir.Type{}
	if value, err := evaluator.Resolve(expr); err != nil || value.Known() {
		t.Fatal(value, err)
	}
	input = ir.Type{Intrinsic: ir.Number, Confidence: ir.Exact}
	var exceeded *ir.LimitError
	if value, err := evaluator.Resolve(expr); !errors.As(err, &exceeded) || value.Known() {
		t.Fatal(value, err)
	}
}
