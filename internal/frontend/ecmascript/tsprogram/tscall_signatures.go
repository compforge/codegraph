package tsprogram

import (
	"context"
	"slices"
	"strconv"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/checker"
)

// +spec=Ignore SDK error recovery for an incomplete contract. Only the
// signature selected by the SDK may contribute a result. A second viable
// signature vetoes that evidence, regardless of declaration order.
// +link=component://docs/frontend/typescript.md#声明环境
func (b *Batch) acceptsSummaryCall(c *checker.Checker, call *ast.Node) (bool, error) {
	chosen := c.GetResolvedSignature(call)
	if chosen == nil || chosen.Declaration() == nil {
		return true, nil
	}
	decl := chosen.Declaration()
	file := ast.GetSourceFileOfNode(decl)
	if file == nil || !b.Queries.SignatureFiles[file.FileName().AsString()] || (!ast.IsCallSignatureDeclaration(decl) && !ast.IsMethodSignatureDeclaration(decl)) {
		return true, nil
	}
	candidates := c.GetCallSignatures(c.GetTypeAtLocation(call.Expression()))
	if len(candidates) == 1 && len(decl.TypeParameters()) != 1 {
		return true, nil
	}
	if len(candidates) == 0 || len(call.TypeArguments()) > len(decl.TypeParameters()) || !consistentArguments(c, call, chosen) {
		return false, nil
	}
	matched := false
	checked := map[int]bool{}
	for _, sig := range candidates {
		if err := b.charge(); err != nil {
			return false, err
		}
		other := sig.Declaration()
		if other == nil || ast.GetSourceFileOfNode(other) != file {
			return false, nil
		}
		if other == decl {
			matched = true
		} else if consistentArguments(c, call, sig) {
			return false, nil
		}
		for i, p := range other.Parameters() {
			if i >= len(call.Arguments()) || checked[i] || p.Type() == nil || !ast.IsTypeLiteralNode(p.Type()) {
				continue
			}
			checked[i] = true
			arg := ast.SkipParentheses(call.Arguments()[i])
			if !ast.IsObjectLiteralExpression(arg) {
				return false, nil
			}
			names := map[string]bool{}
			for _, field := range arg.Properties() {
				if err := b.charge(); err != nil {
					return false, err
				}
				if !ast.IsPropertyAssignment(field) || ast.IsComputedPropertyName(field.Name()) {
					return false, nil
				}
				key, ok := ast.TryGetTextOfPropertyName(field.Name())
				if !ok || names[key] || key == "__proto__" {
					return false, nil
				}
				names[key] = true
				switch ast.SkipParentheses(field.Initializer()).Kind {
				case ast.KindTrueKeyword, ast.KindFalseKeyword, ast.KindStringLiteral:
				default:
					return false, nil
				}
			}
		}
	}
	return matched, nil
}

// A generic identity transports its sole input. Other methods can have
// an independent result even if an argument is not understood.
func summaryIdentity(c *checker.Checker, selected *checker.Signature, files map[string]bool) bool {
	if len(files) == 0 || selected == nil || selected.Declaration() == nil || selected.Target() == nil {
		return false
	}
	d := selected.Declaration()
	if !files[ast.GetSourceFileOfNode(d).FileName().AsString()] {
		return false
	}
	sig := selected.Target()
	if len(sig.TypeParameters()) != 1 || len(sig.Parameters()) != 1 || sig.MinArgumentCount() != 1 || sig.HasRestParameter() {
		return false
	}
	t := sig.TypeParameters()[0]
	return c.GetReturnTypeOfSignature(sig) == t && c.GetTypeAtPosition(sig, 0) == t
}

// Follow value inputs only. Keep the selected key on a copy or branch,
// so a different entry in the same literal cannot veto a valid result.
func (b flowChecks) acceptsSummaryPath(ctx context.Context, c *checker.Checker, recv *ast.Node) (bool, error) {
	type source struct{ node, key *ast.Node }
	pending := []source{{recv, nil}}
	seen := map[source]bool{}
	for len(pending) > 0 {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		i := len(pending) - 1
		item := pending[i]
		pending = pending[:i]
		if seen[item] {
			continue
		}
		seen[item] = true
		if err := b.charge(); err != nil {
			return false, err
		}
		n, key := ast.SkipParentheses(item.node), item.key
		switch {
		case ast.IsCallExpression(n):
			if ok, err := b.acceptsSummaryCall(c, n); err != nil || !ok {
				return false, err
			}
			if len(n.Arguments()) == 1 && summaryIdentity(c, c.GetResolvedSignature(n), b.Queries.SignatureFiles) {
				pending = append(pending, source{n.Arguments()[0], key})
			}
			pending = append(pending, source{n.Expression(), nil})
		case ast.IsConditionalExpression(n):
			x := n.AsConditionalExpression()
			pending = append(pending, source{x.WhenTrue, key}, source{x.WhenFalse, key})
		case ast.IsLogicalOrCoalescingBinaryExpression(n):
			x := n.AsBinaryExpression()
			pending = append(pending, source{x.Left, key}, source{x.Right, key})
		case ast.IsAwaitExpression(n), ast.IsNonNullExpression(n), ast.IsSatisfiesExpression(n), ast.IsSpreadElement(n), ast.IsConstAssertion(n):
			pending = append(pending, source{n.Expression(), key})
		case ast.IsPropertyAccessExpression(n):
			pending = append(pending, source{n.Expression(), n.Name()})
		case ast.IsElementAccessExpression(n):
			k := ast.SkipParentheses(n.AsElementAccessExpression().ArgumentExpression)
			pending = append(pending, source{n.Expression(), k}, source{k, nil})
		case ast.IsObjectLiteralExpression(n):
			var selected *ast.Symbol
			static := key != nil && (ast.IsIdentifier(key) && (ast.IsPropertyAccessExpression(key.Parent) || ast.IsBindingElement(key.Parent)) || ast.IsStringLiteralLike(key) || ast.IsNumericLiteral(key))
			if static {
				selected = c.GetPropertyOfType(c.GetTypeAtLocation(n), key.Text())
			}
		fields:
			for _, field := range slices.Backward(n.Properties()) {
				if err := b.charge(); err != nil {
					return false, err
				}
				if static && (ast.IsPropertyAssignment(field) || ast.IsShorthandPropertyAssignment(field)) {
					if name, ok := ast.TryGetTextOfPropertyName(field.Name()); ok && name != key.Text() {
						continue
					}
				}
				// A spread can retain a declaration in another object or file.
				if selected != nil && selected.ValueDeclaration() != nil && selected.ValueDeclaration().Parent == n && field != selected.ValueDeclaration() {
					continue
				}
				switch {
				case ast.IsPropertyAssignment(field):
					pending = append(pending, source{field.Initializer(), nil})
				case ast.IsShorthandPropertyAssignment(field):
					pending = append(pending, source{field.Name(), nil})
				case ast.IsSpreadAssignment(field):
					pending = append(pending, source{field.Expression(), key})
					// A required own key selected from this literal overwrites
					// every earlier spread. Later inputs have already been checked.
					if selected != nil && selected.ValueDeclaration() != nil && selected.Flags()&ast.SymbolFlagsOptional == 0 && selected.CheckFlags()&ast.CheckFlagsPartial == 0 {
						obj := ast.SkipParentheses(field.Expression())
						if ast.IsObjectLiteralExpression(obj) && selected.ValueDeclaration().Parent == obj {
							break fields
						}
					}
				}
			}
		case ast.IsArrayLiteralExpression(n):
			items := n.Elements()
			if key != nil && (ast.IsNumericLiteral(key) || ast.IsStringLiteralLike(key)) {
				if slot, err := strconv.Atoi(key.Text()); err == nil && slot >= 0 && slot < len(items) && !slices.ContainsFunc(items[:slot+1], ast.IsSpreadElement) {
					items = items[slot : slot+1]
				}
			}
			for _, item := range items {
				pending = append(pending, source{item, nil})
			}
		case ast.IsIdentifier(n):
			sym := c.GetSymbolAtLocation(n)
			if ast.IsShorthandPropertyAssignment(n.Parent) {
				sym = c.GetShorthandAssignmentValueSymbol(n.Parent)
			}
			decl := uniqueValueDeclaration(sym)
			if decl == nil {
				continue
			}
			if ast.IsVariableDeclaration(decl) && decl.Type() == nil {
				if !ast.IsVarConst(decl) {
					values, err := b.summaryStores(ctx, c, n, decl, sym)
					if err != nil {
						return false, err
					}
					if len(values) > 0 {
						for _, v := range values {
							pending = append(pending, source{v, key})
						}
						continue
					}
				}
				if decl.Initializer() != nil && decl.End() <= n.Pos() {
					pending = append(pending, source{decl.Initializer(), key})
				}
			}
			if ast.IsBindingElement(decl) {
				if base, field := MemberOperand(decl); base != nil {
					pending = append(pending, source{base, field})
				}
			}
		}
	}
	return true, nil
}

// A checker recovery type may survive an incompatible overwrite. Inspect
// each SDK predecessor up to its first definite store of this same symbol.
func (b flowChecks) summaryStores(ctx context.Context, c *checker.Checker, read, decl *ast.Node, sym *ast.Symbol) ([]*ast.Node, error) {
	var values []*ast.Node
	seen := map[*ast.FlowNode]bool{}
	pending := []*ast.FlowNode{read.FlowNodeData().FlowNode}
	for len(pending) > 0 {
		i := len(pending) - 1
		flow := pending[i]
		pending = pending[:i]
		if flow == nil || seen[flow] {
			continue
		}
		seen[flow] = true
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := b.charge(); err != nil {
			return nil, err
		}
		if flow.Flags&ast.FlowFlagsAssignment != 0 {
			n := flow.Node
			if n == decl && decl.Initializer() != nil {
				values = append(values, decl.Initializer())
				continue
			}
			if ast.IsIdentifier(n) && c.GetSymbolAtLocation(n) == sym && ast.IsAssignmentExpression(n.Parent, true) {
				values = append(values, n.Parent.AsBinaryExpression().Right)
				continue
			}
		}
		if flow.Antecedent != nil {
			pending = append(pending, flow.Antecedent)
		}
		for a := flow.Antecedents; a != nil; a = a.Next {
			pending = append(pending, a.Flow)
		}
	}
	return values, nil
}
