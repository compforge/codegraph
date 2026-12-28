package tsprogram

import (
	"slices"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/checker"
	"github.com/buke/typescript-go-internal/v7/pkg/tspath"

	"github.com/compforge/codegraph/pkg"
)

// +spec=An exact data access requires the checked receiver to reach an
// explicit annotation through projections that preserve its identity.
// +link=component://docs/frontend/typescript.md#可见性与类型关系
// +case=component://tests/semantics/value_binding_test.go
func (b *Batch) directProperty(c *checker.Checker, site pkg.MemberSite, recv, name *ast.Node, member pkg.Location) (PropertyProof, error) {
	use := b.PropertyUses[site]
	if use != pkg.Reads && use != pkg.Writes || !ast.IsAccessExpression(name.Parent) || ast.IsOptionalChain(name.Parent) {
		return 0, nil
	}
	t := c.GetTypeAtLocation(recv)
	d := ownDataProperty(c, t, site.Name)
	if d == nil || sourceName(d) != member {
		return 0, nil
	}
	ok, err := b.explicitReceiver(c, recv)
	if !ok || err != nil {
		return 0, err
	}
	if len(t.Symbol().Declarations()) > 1 {
		return MergedProperty, nil
	}
	return DirectProperty, nil
}

func declaredDataProperty(c *checker.Checker, t *checker.Type, key string) *ast.Node {
	if t == nil || t.Flags()&checker.TypeFlagsObject == 0 || t.Symbol() == nil {
		return nil
	}
	prop := c.GetPropertyOfType(t, key)
	if prop == nil || len(prop.Declarations()) != 1 || prop.Flags()&ast.SymbolFlagsOptional != 0 || prop.CheckFlags()&ast.CheckFlagsMapped != 0 {
		return nil
	}
	d := prop.Declarations()[0]
	if !(ast.IsPropertySignatureDeclaration(d) || ast.IsPropertyDeclaration(d)) || d.Type() == nil || !ast.IsIdentifier(d.Name()) || !slices.Contains(t.Symbol().Declarations(), d.Parent) {
		return nil
	}
	return d
}

func ownDataProperty(c *checker.Checker, t *checker.Type, key string) *ast.Node {
	d := declaredDataProperty(c, t, key)
	if d == nil || !ast.IsTypeLiteralNode(d.Parent) && len(d.Parent.TypeParameters()) != 0 {
		return nil
	}
	value := c.GetTypeOfPropertyOfType(t, key)
	if value == nil || value.Flags()&(checker.TypeFlagsAnyOrUnknown|checker.TypeFlagsInstantiable) != 0 || value != c.GetTypeFromTypeNode(d.Type()) || len(c.GetCallSignatures(value)) != 0 || len(c.GetConstructSignatures(value)) != 0 {
		return nil
	}
	return d
}

// The default project may resolve package names through workspace mappings.
// Only direct relative imports may carry an exact source across documents.
func directSymbol(c *checker.Checker, id *ast.Node) *ast.Symbol {
	s := c.GetSymbolAtLocation(id)
	if s == nil {
		return nil
	}
	if s.Flags()&ast.SymbolFlagsAlias == 0 {
		return s
	}
	if len(s.Declarations()) != 1 {
		return nil
	}
	imp := ast.FindAncestorKind(s.Declarations()[0], ast.KindImportDeclaration)
	if imp == nil || !tspath.IsExternalModuleNameRelative(imp.ModuleSpecifier().Text()) {
		return nil
	}
	m := c.GetSymbolAtLocation(imp.ModuleSpecifier())
	target := c.GetAliasedSymbol(s)
	if m == nil || len(m.Declarations()) != 1 || target == nil || len(target.Declarations()) == 0 {
		return nil
	}
	// A split interface can prove an annotation only when every part belongs
	// to the module imported here. Do not follow re-exports or mixed symbols.
	for _, d := range target.Declarations() {
		if len(target.Declarations()) > 1 && (!ast.IsTypeReferenceNode(id.Parent) || !ast.IsInterfaceDeclaration(d)) {
			return nil
		}
		if m.Declarations()[0] != ast.GetSourceFileOfNode(d).AsNode() {
			return nil
		}
	}
	return target
}

// A local alias can hide a configured import or a computed type. Check
// its declaration too, stopping at recursive or instantiated aliases.
func (b *Batch) directAnnotation(c *checker.Checker, n *ast.Node) (bool, error) {
	seen := map[*ast.Node]bool{}
	for n != nil && !seen[n] {
		if err := b.charge(); err != nil {
			return false, err
		}
		seen[n] = true
		switch n.Kind {
		case ast.KindParenthesizedType:
			n = n.Type()
		case ast.KindTypeOperator:
			if n.AsTypeOperatorNode().Operator != ast.KindReadonlyKeyword {
				return false, nil
			}
			n = n.Type()
		case ast.KindArrayType:
			n = n.AsArrayTypeNode().ElementType
		case ast.KindTypeReference:
			id := n.AsTypeReferenceNode().TypeName
			if !ast.IsIdentifier(id) {
				return false, nil
			}
			s := directSymbol(c, id)
			if s == nil {
				return false, nil
			}
			args := n.TypeArguments()
			if len(args) == 0 {
				if s.Flags()&ast.SymbolFlagsTypeAlias == 0 {
					return true, nil
				}
				if len(s.Declarations()) != 1 || !ast.IsTypeAliasDeclaration(s.Declarations()[0]) || len(s.Declarations()[0].TypeParameters()) != 0 {
					return false, nil
				}
				n = s.Declarations()[0].Type()
				continue
			}
			if len(args) != 1 || !bundledSymbol(s) {
				return false, nil
			}
			n = args[0]
		default:
			return ast.IsTypeLiteralNode(n), nil
		}
	}
	return false, nil
}

func (b *Batch) explicitReceiver(c *checker.Checker, n *ast.Node) (bool, error) {
	for {
		if err := b.charge(); err != nil {
			return false, err
		}
		n = ast.SkipParentheses(n)
		t := c.GetTypeAtLocation(n)
		if t.Flags()&checker.TypeFlagsObject == 0 || ast.IsOptionalChain(n) {
			return false, nil
		}
		switch n.Kind {
		case ast.KindIdentifier:
			d := uniqueValueDeclaration(c.GetSymbolAtLocation(n))
			if d == nil {
				return false, nil
			}
			if ast.IsBindingElement(d) {
				root, ok, err := b.directBinding(c, d, t)
				if err != nil || !ok {
					return false, err
				}
				d = root
			}
			if !(ast.IsParameterDeclaration(d) || ast.IsVariableDeclaration(d)) {
				return false, nil
			}
			if d.Type() != nil {
				annotation := c.GetTypeFromTypeNode(d.Type())
				if annotation != c.GetTypeAtLocation(d.Name()) || ast.IsIdentifier(d.Name()) && t != annotation {
					return false, nil
				}
				return b.directAnnotation(c, d.Type())
			}
			if !ast.IsVariableDeclaration(d) || !ast.IsVarConst(d) || d.Initializer() == nil || d.End() > n.Pos() {
				return false, nil
			}
			n = d.Initializer()
		case ast.KindPropertyAccessExpression:
			base := n.Expression()
			field := ownDataProperty(c, c.GetTypeAtLocation(base), n.Name().Text())
			if field == nil || c.GetTypeFromTypeNode(field.Type()) != t {
				return false, nil
			}
			if ok, err := b.directAnnotation(c, field.Type()); err != nil || !ok {
				return false, err
			}
			n = base
		case ast.KindElementAccessExpression:
			base := n.Expression()
			if !ast.IsNumericLiteral(n.AsElementAccessExpression().ArgumentExpression) || c.GetElementTypeOfArrayType(c.GetTypeAtLocation(base)) != t {
				return false, nil
			}
			n = base
		case ast.KindAwaitExpression:
			base := n.Expression()
			promise := c.GetTypeAtLocation(base)
			if !bundledSymbol(promise.Symbol()) || c.GetPromisedTypeOfPromise(promise) != t {
				return false, nil
			}
			n = base
		case ast.KindCallExpression:
			fn := ast.SkipParentheses(n.Expression())
			if !ast.IsIdentifier(fn) || directSymbol(c, fn) == nil {
				return false, nil
			}
			d := uniqueValueDeclaration(runtimeTarget(c, c.GetSymbolAtLocation(fn)))
			if d == nil || !ast.IsFunctionDeclaration(d) || len(d.TypeParameters()) > 0 {
				return false, nil
			}
			if ok, err := b.directAnnotation(c, d.Type()); err != nil || !ok {
				return false, err
			}
			sig := c.GetResolvedSignature(n)
			return sig != nil && sig.Declaration() == d && c.GetTypeFromTypeNode(d.Type()) == t && consistentArguments(c, n, sig), nil
		default:
			return false, nil
		}
	}
}

func (b *Batch) directBinding(c *checker.Checker, d *ast.Node, want *checker.Type) (*ast.Node, bool, error) {
	var path []*ast.Node
	for ast.IsBindingElement(d) {
		if err := b.charge(); err != nil {
			return nil, false, err
		}
		if d.Initializer() != nil || d.AsBindingElement().DotDotDotToken != nil {
			return nil, false, nil
		}
		path = append(path, d)
		d = d.Parent.Parent
	}
	if !(ast.IsParameterDeclaration(d) || ast.IsVariableDeclaration(d)) {
		return nil, false, nil
	}
	var t *checker.Type
	if d.Type() != nil {
		t = c.GetTypeFromTypeNode(d.Type())
	} else if ast.IsVariableDeclaration(d) && d.Initializer() != nil {
		t = c.GetTypeAtLocation(d.Initializer())
	}
	for _, slot := range slices.Backward(path) {
		if t == nil {
			return nil, false, nil
		}
		if ast.IsArrayBindingPattern(slot.Parent) {
			t = c.GetElementTypeOfArrayType(t)
			continue
		}
		key := slot.AsBindingElement().PropertyName
		if key == nil {
			key = slot.Name()
		}
		if !ast.IsIdentifier(key) {
			return nil, false, nil
		}
		field := ownDataProperty(c, t, key.Text())
		if field == nil {
			return nil, false, nil
		}
		if ok, err := b.directAnnotation(c, field.Type()); err != nil || !ok {
			return nil, false, err
		}
		t = c.GetTypeFromTypeNode(field.Type())
	}
	return d, t == want, nil
}
