package tsprogram

import (
	"context"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/checker"

	"github.com/compforge/codegraph/internal/compiler/ir"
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
