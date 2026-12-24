package python

import "github.com/compforge/codegraph/internal/ir"

// An unshadowed isinstance tests a value against a runtime class. The class
// operand still needs ordinary name binding and expression inference.
func (b *flowReader) instanceTest(e *Expression) *ir.BranchTest {
	if e.Kind != "call" || len(e.Children) != 3 {
		return nil
	}
	fn, obj, typ := e.Children[0], e.Children[1], e.Children[2]
	if fn.Kind != "identifier" || fn.Text != "isinstance" || obj.Kind != "identifier" {
		return nil
	}
	if len(b.lexical.Lookup(fn.Text, fn.Span)) != 0 || len(b.lexical.Lookup(obj.Text, obj.Span)) == 0 {
		return nil
	}
	return instanceProof(obj.Text, typ)
}

func instanceProof(name string, typ Expression) *ir.BranchTest {
	operand := ir.ValueExpr{Op: ir.ValueName, Name: typ.Text, Input: typ.Span}
	switch typ.Kind {
	case "identifier":
	case "attribute":
		if len(typ.Children) != 1 || typ.Children[0].Kind != "identifier" {
			return nil
		}
		operand.Qualifier = typ.Children[0].Text
		operand.Input = typ.Children[0].Span
	default:
		return nil
	}
	return &ir.BranchTest{Guard: ir.Guard{Variable: ir.FlowVariable{Name: name}, Operand: typ.Span}, Operand: operand}
}
