package tsprogram

import (
	"slices"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/checker"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

// +spec=Context comes from the containing expression. Only the declared
// parameter and the instantiated callback signature supply parameter types.
// +link=component://docs/compiler/analysis.md#上下文类型
func (b *Batch) callbackInputs(c *checker.Checker, d *ast.Node, expected *CheckedValue, expr *Expression) error {
	path := expected.Key.Path
	fn := d.Parent
	whole := fn
	for ast.IsParenthesizedExpression(whole.Parent) {
		whole = whole.Parent
	}
	if err := b.charge(); err != nil {
		return err
	}
	if len(c.GetCallSignatures(c.GetTypeAtLocation(fn))) != 1 {
		return nil
	}
	callback := CheckedValue{Key: expressionKey(path, whole, ir.ExpectedType), Intrinsic: ir.Callback}
	expected.Inputs = []ir.ExpressionKey{callback.Key}
	parent := whole.Parent
	var input CheckedValue
	switch {
	case ast.IsBinaryExpression(parent) && parent.AsBinaryExpression().Right == whole:
		left := parent.AsBinaryExpression().Left
		if ast.IsAssignmentExpression(parent, true) && ast.IsIdentifier(left) {
			target := uniqueValueDeclaration(c.GetSymbolAtLocation(left))
			if target != nil && (ast.IsParameterDeclaration(target) || ast.IsVariableDeclaration(target)) {
				at := sourceName(target)
				if at.Path == path {
					input.Key = ir.DeclarationTypeKey(path, ir.Span{Start: at.StartByte, End: at.EndByte})
				}
			}
		} else if parent.AsBinaryExpression().OperatorToken.Kind == ast.KindQuestionQuestionToken {
			input.Key = expressionKey(path, left, ir.ExpressionType)
		}
		if input.Key.Path != "" && len(c.GetCallSignatures(c.GetNonNullableType(c.GetTypeAtLocation(left)))) == 1 {
			input.Intrinsic = ir.Callback
		}
	case ast.IsArrowFunction(parent) && parent.Body() == whole:
		if t := c.GetContextualType(parent, checker.ContextFlagsNone); t != nil && len(c.GetCallSignatures(t)) == 1 {
			input = CheckedValue{Key: expressionKey(path, parent, ir.ExpectedType), Intrinsic: ir.Callback}
		}
	case ast.IsPropertyAssignment(parent) && ast.IsObjectLiteralExpression(parent.Parent):
		obj := parent.Parent
		if call := obj.Parent; ast.IsCallExpression(call) {
			if err := b.charge(); err != nil {
				return err
			}
			typ := formalArgument(c, call, obj)
			if p, _ := parameter(typ); p.Valid() {
				bound := checkedValue(p.BoundKey(), c.GetBaseConstraintOfType(typ))
				if bound.Declaration.Path != "" && c.IsTypeAssignableTo(c.GetTypeAtLocation(obj), c.GetBaseConstraintOfType(typ)) {
					expr.Inputs = append(expr.Inputs, bound)
					input = checkedValue(expressionKey(path, obj, ir.ExpectedType), c.GetContextualType(obj, checker.ContextFlagsNone))
					if input.Declaration.Path == "" && input.Intrinsic == "" {
						input = checkedValue(input.Key, c.GetBaseConstraintOfType(typ))
					}
					input.Inputs = []ir.ExpressionKey{bound.Key}
				}
			}
		}
	case ast.IsCallExpression(parent):
		if expected.Parameter.Valid() {
			if err := b.parameterQuery(c, d, whole, parent, expected, &callback, expr); err != nil {
				return err
			}
		}
		if len(b.SummaryTypes) > 0 {
			if err := b.indexedCallback(c, whole, parent, &callback, expr); err != nil {
				return err
			}
		}
		if err := b.callbackResult(c, d, whole, parent, expected, &callback, expr); err != nil {
			return err
		}
	}
	if input.Declaration.Path != "" || input.Intrinsic != "" {
		callback.Inputs = append(callback.Inputs, input.Key)
		expr.Inputs = append(expr.Inputs, input)
	}
	expr.Inputs = append(expr.Inputs, callback)
	return nil
}

func formalArgument(c *checker.Checker, call, arg *ast.Node) *checker.Type {
	sig := c.GetResolvedSignature(call)
	i := slices.Index(call.Arguments(), arg)
	if sig == nil || sig.Target() == nil || sig.Target().HasRestParameter() || i < 0 || i >= len(sig.Target().Parameters()) || slices.ContainsFunc(call.Arguments(), ast.IsSpreadElement) {
		return nil
	}
	return c.GetTypeOfSymbol(sig.Target().Parameters()[i])
}

func callbackParameterType(c *checker.Checker, t *checker.Type, index int) *checker.Type {
	if t == nil || index < 0 {
		return nil
	}
	sigs := c.GetCallSignatures(t)
	if len(sigs) != 1 || sigs[0].HasRestParameter() || index >= len(sigs[0].Parameters()) {
		return nil
	}
	return c.GetTypeOfSymbol(sigs[0].Parameters()[index])
}

// Connect a shared type slot only when it occurs in both the original
// callback parameter and result, and both SDK instantiations agree.
func (b *Batch) callbackResult(c *checker.Checker, d, fn, call *ast.Node, expected, callback *CheckedValue, expr *Expression) error {
	parent := call.Parent
	if !ast.IsPropertyAssignment(parent) || !ast.IsObjectLiteralExpression(parent.Parent) || len(call.TypeArguments()) != 0 {
		return nil
	}
	if err := b.charge(); err != nil {
		return err
	}
	index := slices.Index(d.Parent.Parameters(), d)
	formal := callbackParameterType(c, formalArgument(c, call, fn), index)
	p, _ := parameter(formal)
	if !p.Valid() {
		return nil
	}
	sig := c.GetResolvedSignature(call)
	if callbackParameterType(c, c.GetReturnTypeOfSignature(sig.Target()), index) != formal {
		return nil
	}
	t := c.GetTypeAtLocation(d.Name())
	context := c.GetContextualType(call, checker.ContextFlagsNone)
	if t != callbackParameterType(c, context, index) || t != callbackParameterType(c, c.GetReturnTypeOfSignature(sig), index) {
		return nil
	}
	obj := parent.Parent
	owner := c.GetContextualType(obj, checker.ContextFlagsNone)
	if owner == nil || owner.Symbol() == nil || len(owner.Symbol().Declarations()) != 1 {
		return nil
	}
	declared := owner.Symbol().Declarations()[0]
	if !ast.IsInterfaceDeclaration(declared) && !ast.IsClassDeclaration(declared) {
		return nil
	}
	path := expected.Key.Path
	object := CheckedValue{Key: expressionKey(path, obj, ir.ExpectedType), Declaration: sourceName(declared)}
	if object.Declaration.Path == "" {
		return nil
	}
	if parent := obj.Parent; ast.IsVariableDeclaration(parent) && parent.Type() != nil && c.GetTypeFromTypeNode(parent.Type()) == owner {
		object.Application = ir.SourceLocation{Path: path, Span: expressionKey(path, parent.Type(), ir.ExpressionType).Span}
	}
	result := CheckedValue{Key: expressionKey(path, call, ir.ExpectedType), Intrinsic: ir.Callback, Inputs: []ir.ExpressionKey{object.Key}}
	slot := checkedValue(expressionKey(path, call, ir.TypeArgument), t)
	slot.Key.Slot = p.Slot
	slot.Inputs = []ir.ExpressionKey{result.Key}
	expected.Inputs = append(expected.Inputs, slot.Key)
	callback.Inputs = []ir.ExpressionKey{result.Key}
	expr.Inputs = append(expr.Inputs, object, result, slot)
	return nil
}
