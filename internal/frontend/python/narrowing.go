package python

import (
	"github.com/tamnd/gopy/ast"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

func (d *Dialect) recordOptionalParameter(site Span, node ast.Expr, annotation Expression) {
	union, ok := node.(*ast.BinOp)
	if !ok || union.Op != ast.BitOr {
		return
	}
	typ, ok := nonNoneOperand(annotation)
	if !ok {
		return
	}
	if d.optionalParameters == nil {
		d.optionalParameters = make(map[Span]Expression)
	}
	d.optionalParameters[site] = typ
}

func nonNoneOperand(e Expression) (Expression, bool) {
	if len(e.Children) == 2 {
		if e.Children[0].Kind == "none" {
			return e.Children[1], true
		}
		if e.Children[1].Kind == "none" {
			return e.Children[0], true
		}
	}
	return Expression{}, false
}

// +spec=Only a non-None path through an unchanged T | None parameter
// identifies T. Its class operand belongs to the signature scope.
// +link=component://docs/frontend/python.md#词法绑定与调用
func (b *flowReader) nonNoneTest(e *Expression) *ir.BranchTest {
	obj, ok := nonNoneOperand(*e)
	if !ok || obj.Kind != "identifier" {
		return nil
	}
	bindings := b.lexical.Lookup(obj.Text, obj.Span)
	if len(bindings) != 1 || bindings[0].Scope != b.lexical.ScopeAt(obj.Span) {
		return nil
	}
	typ, ok := b.optionalParameters[bindings[0].NameSite]
	if !ok {
		return nil
	}
	proof := instanceProof(obj.Text, typ)
	if proof != nil {
		proof.Negate = e.Kind == "is"
	}
	return proof
}

func (b *flowReader) instanceTest(e *Expression) *ir.BranchTest {
	if len(b.optionalParameters) > 0 && (e.Kind == "is" || e.Kind == "is_not") {
		return b.nonNoneTest(e)
	}
	// An unshadowed isinstance tests a value against a runtime class.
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
