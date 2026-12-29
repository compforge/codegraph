package tsprogram

import (
	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/checker"
)

// +spec=Only an explicit any surviving at the use site proves dynamic access.
// +why=The checker also uses any for recovery and missing contextual types.
// +link=component://docs/analysis.md#诊断分类
func (b *Batch) dynamicReceiver(c *checker.Checker, n *ast.Node, t *checker.Type) (bool, error) {
	seen := map[*ast.Node]bool{}
	for t != nil && t.Flags()&checker.TypeFlagsAny != 0 && !recoveredType(c, t) {
		if err := b.charge(); err != nil {
			return false, err
		}
		n = ast.SkipParentheses(n)
		if seen[n] {
			return false, nil
		}
		seen[n] = true
		switch {
		case ast.IsAssertionExpression(n):
			return n.Type().Kind == ast.KindAnyKeyword, nil
		case ast.IsCallExpression(n):
			sig := c.GetResolvedSignature(n)
			if sig == nil {
				return false, nil
			}
			d := sig.Declaration()
			if d == nil || !ast.IsFunctionLike(d) || len(n.TypeArguments()) > len(d.TypeParameters()) || !consistentArguments(c, n, sig) {
				return false, nil
			}
			if d.Type() != nil {
				return d.Type().Kind == ast.KindAnyKeyword, nil
			}
			// +spec=An inferred any is not proof. Follow the selected
			// implementation to its single return and verify the source.
			// +link=component://docs/static-analysis-limits.md#反序列化与显式-any
			n = singleReturn(d)
			if n == nil {
				return false, nil
			}
		case ast.IsNonNullExpression(n), ast.IsAwaitExpression(n):
			n = n.Expression()
		case ast.IsAccessExpression(n) && c.GetTypeAtLocation(n.Expression()).Flags()&checker.TypeFlagsAny != 0:
			n = n.Expression()
		case ast.IsIdentifier(n), ast.IsPropertyAccessExpression(n):
			token := n
			if ast.IsPropertyAccessExpression(n) {
				token = n.Name()
			}
			d := uniqueValueDeclaration(c.GetSymbolAtLocation(token))
			if d == nil {
				return false, nil
			}
			switch d.Kind {
			case ast.KindVariableDeclaration, ast.KindParameter, ast.KindPropertySignature, ast.KindPropertyDeclaration:
				if d.Type() != nil {
					return d.Type().Kind == ast.KindAnyKeyword, nil
				}
			}
			// Only follow immutable, earlier bindings within the same source file.
			if !ast.IsVariableDeclaration(d) || !ast.IsVarConst(d) || d.End() >= n.End() || ast.GetSourceFileOfNode(d) != ast.GetSourceFileOfNode(n) {
				return false, nil
			}
			if ast.IsVariableDeclarationList(d.Parent) && ast.IsForOfStatement(d.Parent.Parent) {
				// The iterable itself must trace to explicit any. An
				// inferred any element alone cannot explain its source.
				n = d.Parent.Parent.Expression()
			} else if d.Initializer() != nil {
				n = d.Initializer()
			} else {
				return false, nil
			}
		default:
			return false, nil
		}
		t = c.GetTypeAtLocation(n)
	}
	return false, nil
}
