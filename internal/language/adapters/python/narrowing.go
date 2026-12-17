package python

import "github.com/compforge/codegraph/internal/semantic"

// An unshadowed isinstance tests a value against a runtime class. The class
// operand still needs ordinary name binding and expression inference.
func (b *flowBuilder) instanceTest(e *Expression) (*semantic.TypeGuard, bool) {
	positive := true
	for len(e.Children) == 1 && (e.Kind == "parenthesized_expression" || e.Kind == "not_operator") {
		if e.Kind == "not_operator" {
			positive = !positive
		}
		e = &e.Children[0]
	}
	if e.Kind != "call" || len(e.Children) != 3 {
		return nil, false
	}
	fn, obj, typ := e.Children[0], e.Children[1], e.Children[2]
	if fn.Kind != "identifier" || fn.Text != "isinstance" || obj.Kind != "identifier" {
		return nil, false
	}
	if len(b.lexical.Lookup(fn.Text, fn.Span)) != 0 || len(b.lexical.Lookup(obj.Text, obj.Span)) == 0 {
		return nil, false
	}
	operand := semantic.ValueExpr{Op: semantic.ValueName, Name: typ.Text, Input: typ.Span}
	switch typ.Kind {
	case "identifier":
	case "attribute":
		if len(typ.Children) != 1 || typ.Children[0].Kind != "identifier" {
			return nil, false
		}
		operand.Qualifier = typ.Children[0].Text
		operand.Input = typ.Children[0].Span
	default:
		return nil, false
	}
	if b.Operands == nil {
		b.Operands = make(map[Span]semantic.ValueExpr)
	}
	b.Operands[typ.Span] = operand
	return &semantic.TypeGuard{Variable: semantic.FlowVariable{Name: obj.Text}, Class: typ.Span}, positive
}
