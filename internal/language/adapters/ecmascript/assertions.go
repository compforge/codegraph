package ecmascript

import (
	gts "github.com/odvcencio/gotreesitter"

	"github.com/compforge/codegraph/internal/frontend/syntax"
	"github.com/compforge/codegraph/internal/ir"
)

// Canopy provides the nested type operands. Associate them with the source
// expression here until the outer assertion has a detached operand pair.
func (r *typeReader) assertionOperands(n *gts.Node) (value, target *gts.Node) {
	if n.HasError() {
		return nil, nil
	}
	angle := n.Type(r.lang) == "type_assertion"
	for i := 0; i < n.ChildCount(); i++ {
		child := n.Child(i)
		switch child.Type(r.lang) {
		case "comment", "as", "satisfies":
			continue
		case "type_arguments":
			if !angle {
				return nil, nil
			}
			for j := 0; j < child.ChildCount(); j++ {
				part := child.Child(j)
				switch part.Type(r.lang) {
				case "<", ">", "comment":
					continue
				}
				if target != nil {
					return nil, nil
				}
				target = part
			}
		default:
			if value == nil {
				value = child
			} else if !angle && target == nil {
				target = child
			} else {
				return nil, nil
			}
		}
	}
	return value, target
}

type literalContext uint8

const (
	constContext literalContext = iota + 1
	tupleContext
)

// +spec=An assertion supplies the result type. A contextual constraint
// supplies only the expected type. Both can type inline callback parameters.
// +link=component://docs/analysis.md#表达式类型
func (r *typeReader) recordAssertion(n *gts.Node, operand func(*gts.Node) Span, contexts map[Span]literalContext) {
	value, target := r.assertionOperands(n)
	if value == nil || target == nil {
		return
	}
	flow := r.f.Values
	at := syntax.NodeSpan(n)
	expr := ir.ValueExpr{Op: ir.AliasValue, Input: operand(value)}
	satisfies := n.Type(r.lang) == "satisfies_expression"
	if !satisfies && target.Type(r.lang) == "const" {
		contexts[expr.Input] = constContext
		flow.Values[at] = expr
		return
	}
	ann := r.valueType(target)
	if !satisfies {
		expr.Op, expr.Application = ir.AssertedValue, at
		flow.TypeArguments[at] = []ir.ValueExpr{ann}
	}
	flow.Values[at] = expr
	if ann.Op == 0 {
		return
	}
	for {
		if value.Type(r.lang) == "parenthesized_expression" && value.NamedChildCount() == 1 {
			value = value.NamedChild(0)
			continue
		}
		if value.Type(r.lang) == "as_expression" {
			inner, typ := r.assertionOperands(value)
			if inner != nil && typ != nil && typ.Type(r.lang) == "const" {
				value = inner
				continue
			}
		}
		break
	}
	switch value.Type(r.lang) {
	case "array":
		if satisfies && ann.Intrinsic == ir.Tuple && len(ann.Layers) == 0 {
			contexts[syntax.NodeSpan(value)] = tupleContext
		}
	case "object", "arrow_function", "function_expression":
		r.recordContext(value, ir.TypeContext{Annotation: ann})
	}
}

// A const context extends into literal fields and array items, never
// through a reference to a separately declared mutable object.
func (r *typeReader) recordLiteralContext(n *gts.Node, at Span, contexts map[Span]literalContext) {
	flow := r.f.Values
	switch n.Type(r.lang) {
	case "object":
		for _, field := range flow.Literals[at].Fields {
			if field.Value.End > 0 {
				contexts[field.Value] = constContext
			}
		}
	case "array":
		fixed := true
		for _, item := range flow.Elements[at] {
			if item.Spread {
				fixed = false
				continue
			}
			if contexts[at] == constContext {
				contexts[item.Span] = constContext
			}
		}
		if fixed && flow.Values[at].Op == ir.ArrayValue {
			// Store positions, not a partially solved tuple. Unrelated
			// unknown elements must never become extra solver candidates.
			slots := make([]ir.ValueExpr, len(flow.Elements[at]))
			for i, item := range flow.Elements[at] {
				slots[i] = ir.ValueExpr{Op: ir.AliasValue, Input: item.Span}
			}
			flow.TypeArguments[at] = slots
			flow.Values[at] = ir.ValueExpr{Op: ir.IntrinsicValue, Intrinsic: ir.Tuple, Application: at}
		}
	case "parenthesized_expression":
		if n.NamedChildCount() == 1 {
			contexts[syntax.NodeSpan(n.NamedChild(0))] = constContext
		}
	default:
		if lit, ok := literal(n, r.lang, r.f.Source); ok {
			flow.Values[at] = ir.ValueExpr{Op: ir.IntrinsicValue, Intrinsic: ir.IntrinsicType(lit.Kind), Literal: &lit}
		}
	}
}
