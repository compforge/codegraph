package tsprogram

import (
	"context"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/bundled"
	"github.com/buke/typescript-go-internal/v7/pkg/checker"

	"github.com/compforge/codegraph/pkg"
)

// +spec=An enumeration overload can omit an open index when a spread
// adds a named field. Verify coverage of the selected declaration without
// synthesizing any element types or call targets.
// +link=component://docs/compiler/analysis.md#索引签名
// +case=component://tests/semantics/typescript_collections_test.go
func (b *Batch) coversEnumeration(ctx context.Context, c *checker.Checker, recv *ast.Node, key string, member pkg.Location) (bool, error) {
	if member.Path == "" {
		return true, nil
	}
	call, err := b.enumerationCall(c, recv)
	if err != nil || call == nil {
		return err == nil, err
	}
	sig := c.GetResolvedSignature(call)
	if sig == nil || sig.Declaration() == nil || len(call.Arguments()) != 1 {
		return true, nil
	}
	d := sig.Declaration()
	if !ast.IsMethodSignatureDeclaration(d) || !ast.IsIdentifier(d.Name()) || !ast.IsInterfaceDeclaration(d.Parent) || d.Parent.Name().Text() != "ObjectConstructor" || !bundled.IsBundled(ast.GetSourceFileOfNode(d).FileName().AsString()) {
		return true, nil
	}
	elem := c.GetElementTypeOfArrayType(c.GetTypeAtLocation(call))
	if elem == nil {
		return true, nil
	}
	switch d.Name().Text() {
	case "entries":
		elem = c.GetTypeOfPropertyOfType(elem, "1")
	case "values":
	default:
		return true, nil
	}
	// An entry key, an explicit annotation and an independently narrowed
	// receiver do not depend on this value projection.
	if elem == nil || c.GetNonNullableType(elem) != c.GetNonNullableType(c.GetTypeAtLocation(recv)) {
		return true, nil
	}
	return b.enumerationInputs(ctx, c, call.Arguments()[0], key, member)
}

// Follow only unannotated copies, direct element reads and the input
// slot of a library array callback. Never trace a mapper's output.
func (b *Batch) enumerationCall(c *checker.Checker, n *ast.Node) (*ast.Node, error) {
	for {
		n = ast.SkipParentheses(n)
		switch n.Kind {
		case ast.KindIdentifier:
			d := uniqueValueDeclaration(c.GetSymbolAtLocation(n))
			if d == nil {
				return nil, nil
			}
			root := ast.GetRootDeclaration(d)
			if root.Type() != nil || ast.IsBindingElement(d) && d.Initializer() != nil {
				return nil, nil
			}
			switch root.Kind {
			case ast.KindParameter:
				fn := root.Parent
				if !ast.IsFunctionExpressionOrArrowFunction(fn) || len(fn.Parameters()) == 0 || fn.Parameters()[0] != root || !ast.IsCallExpression(fn.Parent) {
					return nil, nil
				}
				base, key := MemberOperand(fn.Parent.Expression())
				if base == nil || !bundledSymbol(c.GetSymbolAtLocation(key)) || !c.IsArrayType(c.GetTypeAtLocation(base)) {
					return nil, nil
				}
				n = base
			case ast.KindVariableDeclaration:
				if ast.IsVariableDeclarationList(root.Parent) && ast.IsForOfStatement(root.Parent.Parent) {
					iter := root.Parent.Parent.Expression()
					if iter.End() >= n.End() {
						return nil, nil
					}
					n = iter
				} else if ast.IsVarConst(root) && root.Initializer() != nil && root.End() < n.Pos() {
					n = root.Initializer()
				} else {
					return nil, nil
				}
			default:
				return nil, nil
			}
		case ast.KindElementAccessExpression:
			n = n.Expression()
		case ast.KindCallExpression:
			base, key := MemberOperand(n.Expression())
			if base == nil || key.Text() != "find" && key.Text() != "at" || !bundledSymbol(c.GetSymbolAtLocation(key)) {
				return n, nil
			}
			n = base
		default:
			return nil, nil
		}
		if err := b.charge(); err != nil {
			return nil, err
		}
	}
}

func (b *Batch) enumerationInputs(ctx context.Context, c *checker.Checker, arg *ast.Node, key string, member pkg.Location) (bool, error) {
	// Structural assignability cannot distinguish two classes with different
	// implementations of the same method. Compare the actual SDK roots.
	agrees := func(t *checker.Type) bool {
		if t == nil {
			return false
		}
		prop := c.GetPropertyOfType(t, key)
		if prop == nil {
			return false
		}
		roots := c.GetRootSymbols(prop)
		return len(roots) == 1 && len(roots[0].Declarations()) == 1 && sourceName(roots[0].Declarations()[0]) == member
	}
	type source struct {
		node, spread *ast.Node
	}
	pending := []source{{node: arg}}
	seen := map[source]bool{}
	checking := false
	for len(pending) > 0 {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if err := b.charge(); err != nil {
			return false, err
		}
		item := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if seen[item] {
			continue
		}
		seen[item] = true
		n := ast.SkipParentheses(item.node)
		if ast.IsIdentifier(n) {
			d := uniqueValueDeclaration(c.GetSymbolAtLocation(n))
			if d != nil && ast.IsVariableDeclaration(d) && ast.IsVarConst(d) && d.Type() == nil && d.Initializer() != nil && d.End() < n.Pos() {
				init := ast.SkipParentheses(d.Initializer())
				if ast.IsObjectLiteralExpression(init) && len(init.Properties()) == 0 {
					return false, nil
				}
				pending = append(pending, source{init, item.spread})
				continue
			}
		}
		switch {
		case ast.IsNullishCoalesce(n):
			checking = true
			x := n.AsBinaryExpression()
			pending = append(pending, source{x.Left, item.spread}, source{x.Right, item.spread})
			continue
		case ast.IsConditionalExpression(n):
			checking = true
			x := n.AsConditionalExpression()
			pending = append(pending, source{x.WhenTrue, item.spread}, source{x.WhenFalse, item.spread})
			continue
		case ast.IsObjectLiteralExpression(n):
			if len(n.Properties()) == 0 {
				continue
			}
			for _, field := range n.Properties() {
				if ast.IsSpreadAssignment(field) {
					checking = true
					pending = append(pending, source{field.Expression(), field})
				}
			}
		}
		// An ordinary source uses the SDK result unchanged. It is only the
		// branch or spread inputs that might be absent from that result.
		if !checking {
			continue
		}
		t := c.GetNonNullableType(c.GetTypeAtLocation(n))
		if t.Flags()&checker.TypeFlagsAnyOrUnknown != 0 {
			return false, nil
		}
		for _, part := range t.Distributed() {
			indexes := c.GetIndexInfosOfType(part)
			fields := c.GetPropertiesOfType(part)
			if len(indexes) == 0 && len(fields) == 0 && !ast.IsObjectLiteralExpression(n) {
				return false, nil
			}
			for _, idx := range indexes {
				if err := b.charge(); err != nil {
					return false, err
				}
				if !agrees(idx.ValueType()) {
					return false, nil
				}
			}
			for _, field := range fields {
				if err := b.charge(); err != nil {
					return false, err
				}
				// The SDK may have selected a later explicit write for this
				// finite key. That write was checked on the enclosing object.
				if spread := item.spread; spread != nil {
					prop := c.GetPropertyOfType(c.GetTypeAtLocation(spread.Parent), field.Name())
					if prop != nil && len(prop.Declarations()) == 1 {
						d := prop.Declarations()[0]
						if d.Parent == spread.Parent && d.Pos() >= spread.End() {
							continue
						}
					}
				}
				if !agrees(c.GetTypeOfPropertyOfType(part, field.Name())) {
					return false, nil
				}
			}
		}
	}
	return true, nil
}
