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

// +case=Both utility operands share the evaluation budget. An incomplete
// or cyclic key set cannot publish even a partial view of the original.
// +link=component://docs/analysis.md#类型求值
func TestMemberFilterEvaluation(t *testing.T) {
	site := ir.SourceLocation{Path: "api"}
	expr := ir.Type{Expression: &ir.TypeExpression{Operator: ir.OmitType}, TypeReference: ir.TypeReference{Application: site}, Confidence: ir.Exact}
	base := ir.Type{Symbol: ir.SymbolID{Anchor: ir.DeclarationRef("model", 0)}, Confidence: ir.Exact}
	key := ir.Type{Intrinsic: ir.String, Literal: &ir.Literal{Kind: "string", Value: "private"}, Confidence: ir.Speculative}
	resolve := func(keys ir.Type, limit int) (ir.Type, error) {
		budget := ir.NewValueGraph(limit)
		eval := Evaluation{Projection: Projection{Charge: budget.Charge, Read: func(k ir.ExpressionKey) (ir.Type, error) {
			if k.Path != site.Path || k.Role != ir.TypeArgument || k.Slot > 1 {
				t.Fatal(k)
			}
			if k.Slot == 0 {
				return base, nil
			}
			return keys, nil
		}}}
		return eval.Resolve(expr)
	}
	for _, invalid := range []ir.Type{expr, {}, Compose(ir.Union, []ir.Type{key, {Intrinsic: ir.String, Confidence: ir.Exact}})} {
		if got, err := resolve(invalid, 16); err != nil || got.Known() {
			t.Fatal(got, err)
		}
	}
	var exceeded *ir.LimitError
	if got, err := resolve(key, 2); !errors.As(err, &exceeded) || got.Known() {
		t.Fatal(got, err)
	}
	got, err := resolve(key, 16)
	if err != nil || !got.Known() || got.Confidence != ir.Speculative || got.AllowsMember("private") || !got.AllowsMember("visible") || !base.AllowsMember("private") {
		t.Fatal(got, err)
	}
}
