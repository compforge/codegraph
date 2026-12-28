package tsprogram

import "github.com/buke/typescript-go-internal/v7/pkg/ast"

// MemberOperand keeps the same receiver and key ranges in the syntax
// facts and the checker project, including nested binding patterns.
// A binding name declares a local. Query the source object at the
// written key, independently of the name receiving its value.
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
	if !ast.IsIdentifier(key) && !ast.IsStringLiteralLike(key) {
		return nil, nil
	}
	// +spec=The checker types each pattern from the argument or iteration
	// element. A default initializer alone cannot represent that input.
	// +link=component://docs/compiler/analysis.md#解构与剩余绑定
	root := ast.GetRootDeclaration(n)
	switch {
	case ast.IsParameterDeclaration(root):
		if ast.IsFunctionLikeDeclaration(root.Parent) && root.Parent.Body() != nil {
			return n.Parent, key
		}
		return nil, nil
	case !ast.IsVariableDeclaration(root):
		return nil, nil
	case ast.IsVariableDeclarationList(root.Parent) && ast.IsForOfStatement(root.Parent.Parent):
		return n.Parent, key
	case root.Initializer() == nil:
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

// +spec=Only consecutive signatures followed by one implementation in
// the same scope can share a callable. Use the SDK symbol's declaration order.
// +link=component://docs/ir/README.md#声明与符号身份
func OverloadImplementation(symbol *ast.Symbol) *ast.Node {
	decls := symbol.Declarations()
	if len(decls) < 2 || symbol.Flags()&ast.SymbolFlagsOptional != 0 {
		return nil
	}
	body := decls[len(decls)-1]
	if !ast.IsFunctionDeclaration(body) && !(ast.IsMethodDeclaration(body) && ast.IsClassLike(body.Parent)) {
		return nil
	}
	if body.Name() == nil || !ast.NodeIsPresent(body.Body()) {
		return nil
	}
	file := ast.GetSourceFileOfNode(body)
	const modifiers = ast.ModifierFlagsStatic | ast.ModifierFlagsPrivate | ast.ModifierFlagsProtected | ast.ModifierFlagsExport | ast.ModifierFlagsDefault
	flags := ast.GetCombinedModifierFlags(body) & modifiers
	for i, d := range decls {
		if d.Kind != body.Kind || d.Parent != body.Parent || ast.GetCombinedModifierFlags(d)&modifiers != flags ||
			d.Flags&ast.NodeFlagsAmbient != 0 || ast.HasAbstractModifier(d) || ast.HasQuestionToken(d) || HasBindingError(file, d) {
			return nil
		}
		if d != body && (d.Body() != nil || d.End() != decls[i+1].Pos()) {
			return nil
		}
	}
	return body
}
