package tsprogram

import (
	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/checker"
)

// +spec=The library getter is instantiated separately on each branch.
// User-defined getters keep the ordinary checker result. A mixed pair
// or a key accepted by only one receiver cannot supply a lookup.
// +link=component://docs/compiler/analysis.md#库签名实例化
func mapBranches(c *checker.Checker, call *ast.Node) *ast.ConditionalExpression {
	if !ast.IsCallExpression(call) || len(call.Arguments()) != 1 || len(call.TypeArguments()) != 0 || !ast.IsOptionalChainRoot(call.Parent) {
		return nil
	}
	base, key := MemberOperand(call.Expression())
	if base == nil || !ast.IsIdentifier(base) || key.Text() != "get" {
		return nil
	}
	d := uniqueValueDeclaration(c.GetSymbolAtLocation(base))
	if d == nil || !ast.IsVariableDeclaration(d) || !ast.IsVarConst(d) || d.Type() != nil || d.Initializer() == nil || d.End() >= base.End() {
		return nil
	}
	init := ast.SkipParentheses(d.Initializer())
	if !ast.IsConditionalExpression(init) {
		return nil
	}
	return init.AsConditionalExpression()
}

func libraryMap(t *checker.Type) bool {
	s := t.Symbol()
	return t.ObjectFlags()&checker.ObjectFlagsReference != 0 && bundledSymbol(s) && (s.Name() == "Map" || s.Name() == "ReadonlyMap")
}

// Keep the original checker result for a narrowed read as well as for
// two user-defined methods. The branches describe the initializer only.
func ordinaryLookup(c *checker.Checker, call *ast.Node) bool {
	choice := mapBranches(c, call)
	if choice == nil {
		return false
	}
	base, _ := MemberOperand(call.Expression())
	if s := c.GetSymbolAtLocation(base); s != nil && c.GetTypeOfSymbol(s) != c.GetTypeAtLocation(base) {
		return true
	}
	for _, branch := range []*ast.Node{choice.WhenTrue, choice.WhenFalse} {
		t := c.GetTypeAtLocation(branch)
		if t.IsUnion() || t.IsIntersection() || libraryMap(t) || t.Flags()&checker.TypeFlagsAnyOrUnknown != 0 {
			return false
		}
	}
	return true
}

// Both sides of a nullish fallback must agree on the actual map
// instance. Recovery at an awaited call can otherwise hide a bad key
// or a missing argument behind its declared return type.
func mapSource(c *checker.Checker, n *ast.Node, t *checker.Type) bool {
	n = ast.SkipParentheses(n)
	if ast.IsNullishCoalesce(n) {
		b := n.AsBinaryExpression()
		if conflictingReceiver(c, b.Left) || c.GetNonNullableType(c.GetTypeAtLocation(b.Left)) != t || c.GetTypeAtLocation(b.Right) != t {
			return false
		}
		n = ast.SkipParentheses(b.Right)
	}
	if ast.IsAwaitExpression(n) {
		n = ast.SkipParentheses(n.Expression())
	}
	if conflictingReceiver(c, n) {
		return false
	}
	if ast.IsCallExpression(n) {
		sig := c.GetResolvedSignature(n)
		return sig != nil && sig.Declaration() != nil && consistentArguments(c, n, sig) && !conflictingReceiver(c, n.Expression())
	}
	return ast.IsIdentifier(n) || ast.IsNonNullExpression(n) || ast.IsNewExpression(n)
}

func lookupResult(c *checker.Checker, call, operand, d *ast.Node, t *checker.Type) *checker.Type {
	if !libraryMap(t) || !mapSource(c, operand, t) || !ast.IsMethodSignatureDeclaration(d) || !ast.IsInterfaceDeclaration(d.Parent) || c.GetSymbolAtLocation(d.Parent.Name()) != t.Symbol() {
		return nil
	}
	base, key := MemberOperand(call.Expression())
	if conflictingReceiver(c, base) || !bundledSymbol(c.GetSymbolAtLocation(key)) {
		return nil
	}
	for _, part := range c.GetTypeAtLocation(base).Distributed() {
		if !libraryMap(part) {
			return nil
		}
	}
	arg := call.Arguments()[0]
	if ast.IsSpreadElement(arg) || c.GetTypeAtLocation(arg).Flags()&(checker.TypeFlagsAnyOrUnknown|checker.TypeFlagsNever) != 0 || conflictingReceiver(c, arg) {
		return nil
	}
	args := c.GetTypeArguments(t)
	if len(args) != 2 || args[0].Flags()&(checker.TypeFlagsAnyOrUnknown|checker.TypeFlagsNever) != 0 || openOperand(args[0]) {
		return nil
	}
	sigs := c.GetCallSignatures(c.GetTypeOfPropertyOfType(t, "get"))
	if len(sigs) != 1 || sigs[0].Declaration() != d || !consistentArguments(c, call, sigs[0]) {
		return nil
	}
	result := c.GetReturnTypeOfSignature(sigs[0])
	if c.GetNonNullableType(result) != args[1] {
		return nil
	}
	access := call.Parent
	if use := access.Parent; ast.IsCallExpression(use) && use.Expression() == access {
		if !ast.IsPropertyAccessExpression(access) || !applicableMethod(c, args[1], access, use) {
			return nil
		}
	}
	return result
}
