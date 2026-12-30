package tsprogram

import (
	"context"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/checker"

	"github.com/compforge/codegraph/internal/ir"
)

// +spec=Retain the checked numeric update consumed by a subscript.
// Its initial operand comes from the loop declaration. A second writer
// prevents treating this pair of inputs as complete.
// +link=component://docs/compiler/analysis.md#表达式类型
func (b flowChecks) indexUpdate(ctx context.Context, c *checker.Checker, read *ast.Node, out *Expression) error {
	index := ast.SkipParentheses(read.AsElementAccessExpression().ArgumentExpression)
	loop := ast.FindAncestorKind(read, ast.KindForStatement)
	if loop == nil || ast.GetContainingFunction(loop) != ast.GetContainingFunction(read) {
		return nil
	}
	step := loop.AsForStatement().Incrementor
	if step == nil || !ast.IsBinaryExpression(step) {
		return nil
	}
	update := step.AsBinaryExpression()
	if !ast.IsCompoundAssignment(update.OperatorToken.Kind) || ast.IsLogicalOrCoalescingAssignmentExpression(step) || !ast.IsIdentifier(update.Left) {
		return nil
	}
	if err := b.charge(); err != nil {
		return err
	}
	sym := c.GetSymbolAtLocation(update.Left)
	d := uniqueValueDeclaration(sym)
	if d == nil || !ast.IsVariableDeclaration(d) || d.Initializer() == nil || d.Parent != loop.AsForStatement().Initializer || !ast.IsLet(d) {
		return nil
	}
	uses := func(n *ast.Node) bool { return ast.IsIdentifier(n) && c.GetSymbolAtLocation(n) == sym }
	if !uses(index) && !(ast.IsBinaryExpression(index) && (uses(index.AsBinaryExpression().Left) || uses(index.AsBinaryExpression().Right))) {
		return nil
	}
	writes, err := b.writesFor(ctx, c, update.Left)
	if err != nil {
		return err
	}
	for w := range writes.all {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := b.charge(); err != nil {
			return err
		}
		if w != update.Left && w != d.Name() && uses(w) {
			return nil
		}
	}
	path := out.Value.Key.Path
	numeric := func(n *ast.Node) CheckedValue {
		return checkedValue(expressionKey(path, n, ir.ExpressionType), c.GetTypeAtLocation(n))
	}
	initial, right, result := numeric(d.Initializer()), numeric(update.Right), numeric(step)
	if initial.Intrinsic != ir.Number || right.Intrinsic != ir.Number || result.Intrinsic != ir.Number || c.GetTypeAtLocation(index).Flags()&checker.TypeFlagsNumberLike == 0 {
		return nil
	}
	result.Inputs = []ir.ExpressionKey{initial.Key, right.Key}
	out.Inputs = append(out.Inputs, initial, right, result)
	return nil
}
