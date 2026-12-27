package tsprogram

import (
	"slices"
	"strings"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/checker"
	"github.com/buke/typescript-go-internal/v7/pkg/scanner"
)

// +spec=Context comes from an identifiable input. An unknown spread
// displaces later tuple positions. A write through a union cannot use
// one constituent's callback signature on behalf of the other branches.
// +link=component://docs/compiler/analysis.md#上下文类型
func stableContext(c *checker.Checker, fn, decl *ast.Node, t *checker.Type) bool {
	for n := fn; n.Parent != nil; n = n.Parent {
		parent := n.Parent
		switch parent.Kind {
		case ast.KindArrayLiteralExpression:
			items := parent.Elements()
			i := slices.Index(items, n)
			if i >= 0 && slices.ContainsFunc(items[:i], ast.IsSpreadElement) {
				return false
			}
		case ast.KindObjectLiteralExpression, ast.KindPropertyAssignment, ast.KindParenthesizedExpression, ast.KindConditionalExpression:
		case ast.KindBinaryExpression:
			if !ast.IsAssignmentExpression(parent, true) || n != parent.AsBinaryExpression().Right {
				return true
			}
			base, key := MemberOperand(parent.AsBinaryExpression().Left)
			if base == nil {
				return true
			}
			owner := c.GetTypeAtLocation(base)
			if !owner.IsUnion() {
				return true
			}
			idx := slices.Index(fn.Parameters(), decl)
			if idx < 0 {
				return false
			}
			for _, part := range owner.Types() {
				member := c.GetTypeOfPropertyOfType(part, key.Text())
				if member == nil {
					return false
				}
				signatures := c.GetCallSignatures(member)
				if len(signatures) != 1 || c.GetTypeAtPosition(signatures[0], idx) != t {
					return false
				}
			}
			return true
		case ast.KindCallExpression:
			return callbackSource(c, parent)
		default:
			return true
		}
	}
	return true
}

// +spec=The factory contract only applies to one literal key and a
// unique callable. The SDK resolves the indexed access and substitutes
// the callback parameter. An invalid application cannot supply an input.
// +link=component://docs/frontend/typescript.md#声明环境
func indexedFactory(c *checker.Checker, call *ast.Node) (owner *ast.Node, indexed bool) {
	if !ast.IsCallExpression(call) {
		return nil, false
	}
	sig := c.GetResolvedSignature(call)
	if sig == nil || sig.Declaration() == nil {
		return nil, false
	}
	d := sig.Declaration()
	if !ast.IsCallSignatureDeclaration(d) || len(d.TypeParameters()) != 2 || !strings.HasPrefix(ast.GetSourceFileOfNode(d).FileName().AsString(), "/node_modules/.codegraph/") {
		return nil, false
	}
	args := call.Arguments()
	if len(args) != 2 || len(call.TypeArguments()) != 0 || !consistentArguments(c, call, sig) {
		return nil, true
	}
	key := args[1]
	if !ast.IsStringLiteral(key) || key.Text() == "" || key.End()-scanner.GetTokenPosOfNode(key, ast.GetSourceFileOfNode(key), false) != len(key.Text())+2 {
		return nil, true
	}
	t := c.GetTypeAtLocation(args[0])
	if t.IsUnion() || t.IsIntersection() || t.Flags()&checker.TypeFlagsAnyOrUnknown != 0 || conflictingReceiver(c, args[0]) {
		return nil, true
	}
	member := c.GetPropertyOfType(t, key.Text())
	if member == nil || member.Flags()&ast.SymbolFlagsOptional != 0 || len(c.GetRootSymbols(member)) != 1 {
		return nil, true
	}
	value := c.GetTypeOfPropertyOfType(t, key.Text())
	if value == nil || value.IsUnion() || len(c.GetCallSignatures(value)) != 1 {
		return nil, true
	}
	return args[0], true
}

// A caller-supplied project may use the same file names. Only a
// carrier recorded in this batch can impose a summary restriction.
func (b *Batch) indexedInput(c *checker.Checker, d *ast.Node) (bool, error) {
	if d == nil || !ast.IsParameterDeclaration(d) || d.Type() != nil || d.Parent == nil || d.Parent.Parent == nil || !ast.IsCallExpression(d.Parent.Parent) {
		return true, nil
	}
	call := d.Parent.Parent
	base, _ := MemberOperand(ast.SkipParentheses(call.Expression()))
	if base == nil || b.summaryID(c.GetTypeAtLocation(base)) == "" {
		return true, nil
	}
	base = ast.SkipParentheses(base)
	for ast.IsIdentifier(base) {
		if err := b.charge(); err != nil {
			return false, err
		}
		decl := uniqueValueDeclaration(c.GetSymbolAtLocation(base))
		if decl == nil || !ast.IsVariableDeclaration(decl) || !ast.IsVarConst(decl) || decl.Type() != nil || decl.Initializer() == nil || decl.End() >= base.End() {
			return true, nil
		}
		base = ast.SkipParentheses(decl.Initializer())
	}
	owner, indexed := indexedFactory(c, base)
	return !indexed || owner != nil, nil
}

func callbackSource(c *checker.Checker, call *ast.Node) bool {
	base, key := MemberOperand(ast.SkipParentheses(call.Expression()))
	if base == nil || !bundledSymbol(c.GetSymbolAtLocation(key)) {
		return true
	}
	base = ast.SkipParentheses(base)
	if ast.IsAccessExpression(base) && conflictingReceiver(c, base) {
		return false
	}
	if !ast.IsCallExpression(base) {
		return true
	}
	fn := ast.SkipParentheses(base.Expression())
	if _, name := MemberOperand(fn); name != nil && bundledSymbol(c.GetSymbolAtLocation(name)) {
		for _, arg := range base.Arguments() {
			a := c.GetTypeAtLocation(arg).Alias()
			if a.Symbol() != nil && bundledSymbol(a.Symbol()) && len(a.TypeArguments()) > 0 && recoveredType(c, a.TypeArguments()[0]) {
				return false
			}
		}
	}
	// Multiple anonymous method signatures can impose different inputs
	// even when recovery happens to select one method declaration.
	sigs := c.GetCallSignatures(c.GetTypeAtLocation(fn))
	if len(sigs) > 1 {
		for _, sig := range sigs {
			d := sig.Declaration()
			if d != nil && ast.IsMethodSignatureDeclaration(d) && ast.IsTypeLiteralNode(d.Parent) && c.GetReturnTypeOfSignature(sig) != c.GetReturnTypeOfSignature(sigs[0]) {
				return false
			}
		}
	}
	return true
}

// The SDK hides the implementation from the list of overload signatures.
// Check its callback parameter when that sole visible overload and the
// implementation both provide a concrete slot, including tuple rest slots.
func compatibleImplementation(c *checker.Checker, call, fn, decl *ast.Node, t *checker.Type, sig *checker.Signature) bool {
	d := sig.Declaration()
	if d == nil || !ast.IsFunctionDeclaration(d) || d.Name() == nil || d.Body() != nil {
		return true
	}
	s := c.GetSymbolAtLocation(d.Name())
	if s == nil {
		return false
	}
	arg, param := slices.Index(call.Arguments(), fn), slices.Index(fn.Parameters(), decl)
	if arg < 0 || param < 0 {
		return false
	}
	for _, impl := range s.Declarations() {
		if !ast.IsFunctionDeclaration(impl) || impl.Body() == nil {
			continue
		}
		input := c.GetTypeAtPosition(c.GetSignatureFromDeclaration(impl), arg)
		fns := c.GetCallSignatures(input)
		if len(fns) == 1 {
			slot := c.GetTypeAtPosition(fns[0], param)
			if !openOperand(slot) && slot.IsClass() && t.IsClass() && slot.Symbol() != t.Symbol() {
				return false
			}
		}
	}
	return true
}
