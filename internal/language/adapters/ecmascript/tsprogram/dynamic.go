package tsprogram

import (
	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/checker"
)

// +spec=Only an explicit any surviving at the use site proves dynamic access.
// +why=The checker also uses any for recovery and missing contextual types.
// +link=component://docs/build.md#诊断分类
func (b *Batch) dynamicReceiver(c *checker.Checker, n *ast.Node, t *checker.Type) (bool, error) {
	for t != nil && t.Flags()&checker.TypeFlagsAny != 0 && !recoveredType(c, t) {
		if err := b.charge(); err != nil {
			return false, err
		}
		n = ast.SkipParentheses(n)
		switch {
		case ast.IsAssertionExpression(n):
			return n.Type().Kind == ast.KindAnyKeyword, nil
		case ast.IsCallExpression(n):
			sig := c.GetResolvedSignature(n)
			if sig == nil {
				return false, nil
			}
			d := sig.Declaration()
			if d == nil || !ast.IsFunctionLike(d) || d.Type() == nil || d.Type().Kind != ast.KindAnyKeyword {
				return false, nil
			}
			return len(n.TypeArguments()) <= len(d.TypeParameters()) && consistentArguments(c, n, sig), nil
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
			// Only follow immutable, earlier aliases within the same source file.
			if !ast.IsVariableDeclaration(d) || !ast.IsVarConst(d) || d.Initializer() == nil || d.End() >= n.End() || ast.GetSourceFileOfNode(d) != ast.GetSourceFileOfNode(n) {
				return false, nil
			}
			n = d.Initializer()
		default:
			return false, nil
		}
		t = c.GetTypeAtLocation(n)
	}
	return false, nil
}
