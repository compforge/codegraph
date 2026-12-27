package tsprogram

import (
	"slices"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/checker"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

// +spec=A parameter property connects the instance to one constructor
// argument. The instantiated SDK types must agree at each of these sites.
// +link=component://docs/compiler/analysis.md#泛型实参推导
func (b *Batch) constructorInput(c *checker.Checker, call *ast.Node, expr *Expression) error {
	if !ast.IsPropertyAccessExpression(call.Expression()) {
		return nil
	}
	target := call.Expression()
	field := target.Expression()
	if !ast.IsPropertyAccessExpression(field) || !ast.IsNewExpression(field.Expression()) || target.Name().Text() != "get" {
		return nil
	}
	outer := field.Expression()
	if len(outer.TypeArguments()) != 0 || slices.ContainsFunc(outer.Arguments(), ast.IsSpreadElement) || len(call.Arguments()) != 1 {
		return nil
	}
	if err := b.charge(); err != nil {
		return err
	}
	if !bundledSymbol(c.GetSymbolAtLocation(target.Name())) || invalidConstruction(c, outer) {
		return nil
	}
	sym := c.GetSymbolAtLocation(field.Name())
	if sym == nil {
		return nil
	}
	roots := c.GetRootSymbols(sym)
	if len(roots) != 1 || len(roots[0].Declarations()) != 1 {
		return nil
	}
	d := roots[0].Declarations()[0]
	if !ast.IsParameterPropertyDeclaration(d, d.Parent) || d.Type() == nil || d.Initializer() != nil || !ast.IsClassDeclaration(d.Parent.Parent) {
		return nil
	}
	sig := c.GetResolvedSignature(outer)
	if sig == nil || sig.Declaration() != d.Parent {
		return nil
	}
	pos := slices.Index(d.Parent.Parameters(), d)
	if pos < 0 || pos >= len(outer.Arguments()) {
		return nil
	}
	inner := ast.SkipParentheses(outer.Arguments()[pos])
	if !ast.IsNewExpression(inner) || !bundledSymbol(c.GetSymbolAtLocation(inner.Expression())) || invalidConstruction(c, inner) {
		return nil
	}
	if err := b.charge(); err != nil {
		return err
	}
	slot := c.GetTypeFromTypeNode(d.Type())
	if !slot.IsTypeParameter() || slot.Symbol() == nil || len(slot.Symbol().Declarations()) != 1 {
		return nil
	}
	index := slices.Index(d.Parent.Parent.TypeParameters(), slot.Symbol().Declarations()[0])
	instance := c.GetTypeAtLocation(outer)
	collection := c.GetTypeAtLocation(inner)
	if index < 0 || instance.ObjectFlags()&checker.ObjectFlagsReference == 0 || collection.ObjectFlags()&checker.ObjectFlagsReference == 0 || !bundledSymbol(collection.Symbol()) || collection.Symbol().Name() != "Map" {
		return nil
	}
	args := c.GetTypeArguments(instance)
	if index >= len(args) || args[index] != collection || c.GetTypeAtLocation(field) != collection {
		return nil
	}
	element := c.GetTypeArguments(collection)
	if len(element) != 2 || c.GetNonNullableType(c.GetTypeAtLocation(call)) != element[1] {
		return nil
	}
	path := expr.Value.Key.Path
	application := expressionKey(path, inner, ir.TypeArgument)
	application.Slot = 1
	read := checkedValue(application, element[1])
	parameter := expressionKey(path, outer, ir.TypeArgument)
	parameter.Slot = index
	argument := CheckedValue{Key: parameter, Library: collection.Symbol().Name(), Application: ir.SourceLocation{Path: path, Span: application.Span}}
	expr.Inputs = append(expr.Inputs, argument, read)
	expr.Value.Inputs = []ir.ExpressionKey{parameter, application}
	return nil
}
