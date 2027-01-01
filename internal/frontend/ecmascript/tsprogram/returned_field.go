package tsprogram

import (
	"context"
	"slices"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/astnav"
	"github.com/buke/typescript-go-internal/v7/pkg/checker"
	"github.com/buke/typescript-go-internal/v7/pkg/scanner"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// Reject side effects that would make a construction stale before it
// reaches the literal. This inspects syntax without resolving sibling types.
func (b *Batch) stableLiteralFactory(ctx context.Context, body *ast.Node) (bool, error) {
	statements := body.Statements()
	if len(statements) == 0 || !ast.IsReturnStatement(statements[len(statements)-1]) {
		return false, nil
	}
	for _, stmt := range statements[:len(statements)-1] {
		if !ast.IsVariableStatement(stmt) || !ast.IsVarConst(stmt.AsVariableStatement().DeclarationList) {
			return false, nil
		}
	}
	return b.checkFactoryBody(ctx, body, func(n *ast.Node) bool {
		return ast.IsFunctionLike(n) || ast.IsCallExpression(n) || ast.IsAssignmentExpression(n, true) || ast.IsDeleteExpression(n) || ast.IsComputedPropertyName(n) || ast.IsTaggedTemplateExpression(n) || ast.IsNewExpression(n) && len(n.Arguments()) != 0
	})
}

func (b *Batch) checkFactoryBody(ctx context.Context, body *ast.Node, reject func(*ast.Node) bool) (bool, error) {
	var err error
	var unsafe func(*ast.Node) bool
	unsafe = func(n *ast.Node) bool {
		if err = ctx.Err(); err != nil {
			return true
		}
		if err = b.charge(); err != nil {
			return true
		}
		if reject(n) {
			return true
		}
		return n.ForEachChild(unsafe)
	}
	invalid := body.ForEachChild(unsafe)
	return !invalid, err
}

// +spec=An unknown spread can erase the type of the entire returned
// object. Flow supplies the surviving writers. The checker must agree
// on the factory, concrete construction and member at every writer.
// +link=component://docs/compiler/analysis.md#对象字面量
func (b *Batch) returnedField(ctx context.Context, c *checker.Checker, origins receiverOrigins, site pkg.MemberSite, recv *ast.Node, positions map[pkg.Location]*ast.Node, proofs []pkg.ReceiverType) (bool, error) {
	if !ast.IsPropertyAccessExpression(recv) || !ast.IsCallExpression(recv.Expression()) || b.Expressions == nil || proofs[0].Class.Path == "" {
		return false, nil
	}
	call := recv.Expression()
	callee := call.Expression()
	if !ast.IsIdentifier(callee) || len(call.TypeArguments()) != 0 || conflictingReceiver(c, callee) {
		return false, nil
	}
	fn := uniqueValueDeclaration(runtimeTarget(c, c.GetSymbolAtLocation(callee)))
	if fn == nil || !ast.IsFunctionDeclaration(fn) || fn.Type() != nil || fn.Body() == nil || fn.BodyData().AsteriskToken != nil || ast.IsAsyncFunction(fn) || len(fn.TypeParameters()) != 0 {
		return false, nil
	}
	sig := c.GetResolvedSignature(call)
	if sig == nil || sig.Declaration() != fn || sig.ThisParameter() != nil || sig.HasRestParameter() || !consistentArguments(c, call, sig) {
		return false, nil
	}
	if ok, err := b.stableLiteralFactory(ctx, fn.Body()); err != nil || !ok {
		return false, err
	}
	factory := sourceName(fn)
	at := pkg.Location{Path: site.Path, StartByte: site.ReceiverStartByte, EndByte: site.ReceiverEndByte}
	expr := Expression{Value: CheckedValue{Key: expressionKey(site.Path, recv, ir.ExpressionType), Declaration: proofs[0].Class}}
	for i, input := range b.Projections[site] {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if err := b.charge(); err != nil {
			return false, err
		}
		operand := positions[input.Operand]
		if input.Factory != factory || proofs[i].Class != proofs[0].Class || proofs[i].Member != proofs[0].Member || !ast.IsIdentifier(operand) || ast.GetContainingFunction(operand) != fn {
			return false, nil
		}
		field := operand.Parent
		if !ast.IsPropertyAssignment(field) || field.Initializer() != operand || !ast.IsIdentifier(field.Name()) || field.Name().Text() != recv.Name().Text() {
			return false, nil
		}
		d := uniqueValueDeclaration(c.GetSymbolAtLocation(operand))
		if d == nil || !ast.IsVariableDeclaration(d) || !ast.IsVarConst(d) || d.Type() != nil || d.Initializer() == nil || d.End() >= operand.End() || ast.GetContainingFunction(d) != fn || !origins.assignedInstance(ctx, c, recv, nil, d.Initializer(), proofs[i]) {
			return false, nil
		}
		property := sourceName(field)
		if property.Path != factory.Path || property.Path == "" {
			return false, nil
		}
		key := expressionKey(property.Path, operand, ir.ExpressionType)
		expr.Fields = append(expr.Fields, property)
		expr.Inputs = append(expr.Inputs, CheckedValue{Key: key, Declaration: proofs[i].Class})
		expr.Value.Inputs = append(expr.Value.Inputs, key)
	}
	b.Expressions[at] = expr
	return true, nil
}

// +spec=The checker can reduce structurally equivalent returns to the
// spread literal. A reachable return of the same input also witnesses
// its declared field. Keep the literal as the value selection.
// +link=component://docs/frontend/typescript.md#局部值的来源
func (b *Batch) returnedUpdate(c *checker.Checker, site pkg.MemberSite, recv *ast.Node, member pkg.Location) (pkg.Location, error) {
	t := c.GetTypeAtLocation(recv)
	prop := c.GetPropertyOfType(t, site.Name)
	if prop == nil || len(prop.Declarations()) != 1 {
		return pkg.Location{}, nil
	}
	key := prop.Declarations()[0]
	if !ast.IsPropertyAssignment(key) && !ast.IsShorthandPropertyAssignment(key) || sourceName(key) != member {
		return pkg.Location{}, nil
	}
	obj := key.Parent
	props := obj.Properties()
	if !ast.IsReturnStatement(obj.Parent) || !ast.IsSpreadAssignment(props[0]) || slices.ContainsFunc(props[1:], ast.IsSpreadAssignment) {
		return pkg.Location{}, nil
	}
	fn := ast.GetContainingFunction(obj)
	base := ast.SkipParentheses(props[0].Expression())
	if fn == nil || !ast.IsFunctionExpressionOrArrowFunction(fn) || !ast.IsCallExpression(fn.Parent) || !ast.IsIdentifier(base) {
		return pkg.Location{}, nil
	}
	param := c.GetSymbolAtLocation(base)
	if len(fn.Parameters()) == 0 || uniqueValueDeclaration(param) != fn.Parameters()[0] {
		return pkg.Location{}, nil
	}
	original := c.GetTypeAtLocation(base)
	field := ownDataProperty(c, original, site.Name)
	if field == nil || !c.IsTypeAssignableTo(t, original) || !c.IsTypeAssignableTo(original, t) {
		return pkg.Location{}, nil
	}
	value := c.GetTypeOfPropertyOfType(t, site.Name)
	if value == nil || value.Flags()&(checker.TypeFlagsAnyOrUnknown|checker.TypeFlagsNever) != 0 {
		return pkg.Location{}, nil
	}
	loc := sourceToken(fn)
	if loc.Path == "" {
		return pkg.Location{}, nil
	}
	exits, err := b.Queries.InlineReturns(loc)
	if err != nil || len(exits) < 2 {
		return pkg.Location{}, err
	}
	file := ast.GetSourceFileOfNode(fn)
	update := expressionKey(loc.Path, obj, ir.ExpressionType).Span
	var updated, unchanged bool
	for _, exit := range exits {
		if err := b.charge(); err != nil {
			return pkg.Location{}, err
		}
		if exit == update {
			updated = true
			continue
		}
		// Match only exits that survived control flow, including finally.
		// A different return with the same key can supply a competing origin.
		expr := returnedExpression(file, exit)
		if expr == nil {
			return pkg.Location{}, nil
		}
		for _, part := range c.GetTypeAtLocation(expr).Distributed() {
			if err := b.charge(); err != nil {
				return pkg.Location{}, err
			}
			if part == original && ast.IsIdentifier(expr) && c.GetSymbolAtLocation(expr) == param {
				unchanged = true
			} else if part.Flags()&checker.TypeFlagsAnyOrUnknown != 0 || c.GetPropertyOfType(part, site.Name) != nil {
				return pkg.Location{}, nil
			}
		}
	}
	if updated && unchanged {
		return sourceName(field), nil
	}
	return pkg.Location{}, nil
}

// Function summaries refer to the extracted tree by byte range. Only
// use a node from this checker when it covers the same expression.
func returnedExpression(file *ast.SourceFile, exit ir.Span) *ast.Node {
	for n := astnav.GetTokenAtPosition(file, exit.Start); n != nil && n.End() <= exit.End; n = n.Parent {
		if n.End() == exit.End && ast.IsExpression(n) && scanner.GetTokenPosOfNode(n, file, false) == exit.Start {
			return ast.SkipParentheses(n)
		}
	}
	return nil
}
