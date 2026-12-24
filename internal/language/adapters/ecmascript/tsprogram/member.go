package tsprogram

import "github.com/buke/typescript-go-internal/v7/pkg/ast"

// MemberOperand keeps the same receiver and key ranges in the syntax
// facts and the checker project, including nested binding patterns.
// A binding element names a local declaration. Query the property of
// the initializer instead, retaining the written key as the read site.
func MemberOperand(n *ast.Node) (*ast.Node, *ast.Node) {
	if ast.IsPropertyAccessExpression(n) && (ast.IsIdentifier(n.Name()) || ast.IsPrivateIdentifier(n.Name())) {
		return n.Expression(), n.Name()
	}
	if ast.IsElementAccessExpression(n) {
		key := ast.SkipOuterExpressions(n.AsElementAccessExpression().ArgumentExpression, ast.OEKParentheses|ast.OEKAssertions)
		if ast.IsStringLiteralLike(key) {
			return n.Expression(), key
		}
		return nil, nil
	}
	if !ast.IsBindingElement(n) || !ast.IsObjectBindingPattern(n.Parent) || n.AsBindingElement().DotDotDotToken != nil {
		return nil, nil
	}
	key := n.AsBindingElement().PropertyName
	if key == nil {
		key = n.Name()
	}
	root := ast.GetRootDeclaration(n)
	if !ast.IsVariableDeclaration(root) || root.Initializer() == nil || !(ast.IsIdentifier(key) || ast.IsStringLiteralLike(key)) {
		return nil, nil
	}
	if ast.IsBindingElement(n.Parent.Parent) {
		return n.Parent.Parent, key
	}
	return root.Initializer(), key
}

// HasBindingError detects SDK recovery at this declaration or name token.
func HasBindingError(file *ast.SourceFile, d *ast.Node) bool {
	for _, diag := range file.BindDiagnostics() {
		if diag.Pos() < d.End() && diag.End() > d.Pos() {
			return true
		}
	}
	return false
}
