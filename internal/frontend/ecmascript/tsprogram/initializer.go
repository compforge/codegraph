package tsprogram

import (
	"strconv"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/checker"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

// +spec=A type assertion takes its type from the target. A satisfies
// expression keeps the checked operand type, including literal identity.
// +link=component://docs/compiler/analysis.md#表达式类型
func (b *Batch) initializerInputs(c *checker.Checker, n *ast.Node, selected *CheckedValue, expr *Expression) error {
	path := selected.Key.Path
	var input CheckedValue
	switch {
	case ast.IsAssertionExpression(n):
		if err := b.charge(); err != nil {
			return err
		}
		input = checkedValue(expressionKey(path, n, ir.TypeArgument), c.GetTypeFromTypeNode(n.Type()))
	case ast.IsSatisfiesExpression(n):
		if err := b.charge(); err != nil {
			return err
		}
		input = checkedValue(expressionKey(path, n.Expression(), ir.ExpressionType), c.GetTypeAtLocation(n.Expression()))
	case ast.IsElementAccessExpression(n):
		return b.indexInputs(c, n, selected, expr)
	case ast.IsAwaitExpression(n):
		return b.awaitInputs(c, n, selected, expr)
	default:
		return nil
	}
	selected.Inputs = []ir.ExpressionKey{input.Key}
	expr.Inputs = append(expr.Inputs, input)
	return nil
}

func literalOffset(read *ast.Node) (int, bool) {
	index := read.AsElementAccessExpression().ArgumentExpression
	if !ast.IsNumericLiteral(index) {
		return 0, false
	}
	i, err := strconv.Atoi(index.Text())
	return i, err == nil && i >= 0
}

type restRead struct {
	read  *ast.Node
	index int
	value *CheckedValue
}

// Preserve both inputs of an indexed read without assigning a type to an
// opaque imported key. Only a verified tuple position demands a sibling.
func (b *Batch) indexInputs(c *checker.Checker, n *ast.Node, value *CheckedValue, expr *Expression) error {
	base, index := n.Expression(), n.AsElementAccessExpression().ArgumentExpression
	path := value.Key.Path
	if err := b.charge(); err != nil {
		return err
	}
	value.Inputs = []ir.ExpressionKey{expressionKey(path, base, ir.ExpressionType), expressionKey(path, index, ir.ExpressionType)}
	if c.GetTypeAtLocation(index).Flags()&checker.TypeFlagsAny != 0 && opaqueKey(c, index) && validIndexKey(c, n) {
		value.Nullable = true
	}
	slot, fixed := literalOffset(n)
	if !ast.IsIdentifier(base) || !fixed {
		return nil
	}
	d := uniqueValueDeclaration(c.GetSymbolAtLocation(base))
	if d != nil && ast.IsBindingElement(d) && d.AsBindingElement().DotDotDotToken != nil && ast.IsIdentifier(d.Name()) && sourceName(d).Path == path {
		declared := CheckedValue{Key: expressionKey(path, d.Name(), ir.DeclarationType)}
		return b.bindingInput(c, d, &declared, expr, &restRead{read: n, index: slot, value: value})
	}
	if d == nil || !ast.IsVariableDeclaration(d) || !ast.IsVarConst(d) || d.Initializer() == nil || d.Type() != nil || sourceName(d).Path != path {
		return nil
	}
	literal := ast.SkipOuterExpressions(d.Initializer(), ast.OEKAssertions|ast.OEKParentheses)
	if !ast.IsArrayLiteralExpression(literal) {
		return nil
	}
	if err := b.charge(); err != nil {
		return err
	}
	tuple := c.GetTypeAtLocation(base)
	if !checker.IsTupleType(tuple) {
		return nil
	}
	args := c.GetTypeArguments(tuple)
	if slot >= len(args) || args[slot] != c.GetTypeAtLocation(n) {
		return nil
	}
	key := expressionKey(path, literal, ir.TypeArgument)
	key.Slot = slot
	value.Inputs = append(value.Inputs, key)
	expr.Inputs = append(expr.Inputs, checkedValue(key, args[slot]))
	return nil
}

// The checked return of finally adopts its receiver's payload. The
// cleanup function does not contribute a type argument to the promise.
func (b *Batch) awaitInputs(c *checker.Checker, n *ast.Node, value *CheckedValue, expr *Expression) error {
	path := value.Key.Path
	if len(b.SummaryTypes) > 0 && ast.IsCallExpression(n.Expression()) {
		if err := b.summaryCollection(c, n, value, expr); err != nil {
			return err
		}
	}
	current := value
	for call := n.Expression(); ast.IsCallExpression(call) && ast.IsPropertyAccessExpression(call.Expression()); {
		target := call.Expression()
		if !bundledSymbol(c.GetSymbolAtLocation(target.Name())) {
			break
		}
		if err := b.charge(); err != nil {
			return err
		}
		typ := c.GetTypeAtLocation(call)
		if !bundledSymbol(typ.Symbol()) || typ.Symbol().Name() != "Promise" {
			break
		}
		payload := c.GetPromisedTypeOfPromise(typ)
		if payload == nil || c.IsNullableType(payload) || payload.Flags()&checker.TypeFlagsAnyOrUnknown != 0 {
			break
		}
		result := checkedValue(expressionKey(path, call, ir.ExpressionType), payload)
		result.Layers = []ir.TypeLayer{ir.PromiseLayer}
		switch target.Name().Text() {
		case "finally":
			if c.GetPromisedTypeOfPromise(c.GetTypeAtLocation(target.Expression())) != payload {
				return nil
			}
		case "then":
			slot := checkedValue(expressionKey(path, call, ir.TypeArgument), payload)
			result.Inputs = []ir.ExpressionKey{slot.Key}
			current.Inputs = []ir.ExpressionKey{result.Key}
			expr.Inputs = append(expr.Inputs, slot, result)
			return nil
		default:
			return nil
		}
		current.Inputs = []ir.ExpressionKey{result.Key}
		expr.Inputs = append(expr.Inputs, result)
		if target.Name().Text() != "finally" {
			break
		}
		current = &expr.Inputs[len(expr.Inputs)-1]
		call = target.Expression()
	}
	return nil
}
