package tsprogram

import (
	"context"
	"strings"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/checker"

	"github.com/compforge/codegraph/pkg"
)

// +spec=Only a bound external import explains a recovery any. Follow
// the SDK's declaration identities, never the spelling of a package or type.
// +link=component://docs/frontend/typescript.md#外部接收者
type externalSource struct {
	*checker.Checker
	flowChecks
	seen map[*ast.Node]bool
	err  error
}

func (x *externalSource) imported(id *ast.Node, value bool) bool {
	s := x.GetSymbolAtLocation(id)
	if s == nil || s.Flags()&ast.SymbolFlagsAlias == 0 || len(s.Declarations()) != 1 {
		return false
	}
	d := s.Declarations()[0]
	if value && ast.IsTypeOnlyImportDeclaration(d) || sourceName(d).Path == "" {
		return false
	}
	if target := x.GetAliasedSymbol(s); target != nil && len(target.Declarations()) > 0 {
		return false
	}
	imp := ast.FindAncestorKind(d, ast.KindImportDeclaration)
	return imp != nil && x.Queries.ExternalImports[sourceToken(ast.GetExternalModuleName(imp))]
}

func (x *externalSource) external(ctx context.Context, n *ast.Node, element bool) bool {
	if n == nil || x.seen[n] || x.err != nil {
		return false
	}
	if x.err = x.charge(); x.err != nil {
		return false
	}
	x.seen[n] = true
	defer delete(x.seen, n)
	switch n.Kind {
	case ast.KindParenthesizedType:
		return x.external(ctx, n.AsParenthesizedTypeNode().Type, element)
	case ast.KindParenthesizedExpression:
		return x.external(ctx, n.Expression(), element)
	case ast.KindIdentifier:
		s := x.GetSymbolAtLocation(n)
		d := uniqueValueDeclaration(s)
		if d == nil || !(ast.IsParameterDeclaration(d) || ast.IsVariableDeclaration(d)) ||
			sourceName(d).Path == "" || d.End() >= n.End() || ast.GetSourceFileOfNode(d) != ast.GetSourceFileOfNode(n) {
			return false
		}
		writes, err := x.writesFor(ctx, x.Checker, n)
		if err != nil {
			x.err = err
			return false
		}
		for w := range writes.all {
			if x.err = x.charge(); x.err != nil || ast.IsIdentifier(w) && x.GetSymbolAtLocation(w) == s {
				return false
			}
		}
		if d.Type() != nil {
			return x.external(ctx, d.Type(), element)
		}
		return ast.IsVariableDeclaration(d) && ast.IsVarConst(d) && x.external(ctx, d.Initializer(), element)
	case ast.KindNewExpression:
		return !element && ast.IsIdentifier(n.Expression()) && x.imported(n.Expression(), true)
	case ast.KindCallExpression:
		fn := ast.SkipParentheses(n.Expression())
		if !ast.IsIdentifier(fn) {
			return false
		}
		sig := x.GetResolvedSignature(n)
		d := uniqueValueDeclaration(runtimeTarget(x.Checker, x.GetSymbolAtLocation(fn)))
		return d != nil && ast.IsFunctionDeclaration(d) && sourceName(d).Path != "" && sig != nil &&
			sig.Declaration() == d && consistentArguments(x.Checker, n, sig) && x.external(ctx, d.Type(), element)
	case ast.KindElementAccessExpression:
		key := n.AsElementAccessExpression().ArgumentExpression
		return !element && x.GetTypeAtLocation(key).Flags()&checker.TypeFlagsNumberLike != 0 &&
			x.IsArrayType(x.GetTypeAtLocation(n.Expression())) && x.external(ctx, n.Expression(), true)
	case ast.KindArrayType:
		return element && x.external(ctx, n.AsArrayTypeNode().ElementType, false)
	case ast.KindImportType:
		t := n.AsImportTypeNode()
		return !element && !t.IsTypeOf && t.Qualifier != nil && ast.IsIdentifier(t.Qualifier) &&
			ast.IsLiteralTypeNode(t.Argument) && x.Queries.ExternalImports[sourceToken(t.Argument.AsLiteralTypeNode().Literal)]
	case ast.KindUnionType:
		for _, part := range n.AsUnionTypeNode().Types.Nodes {
			if !x.external(ctx, part, element) {
				return false
			}
		}
		return true
	case ast.KindTypeReference:
		id := n.AsTypeReferenceNode().TypeName
		if ast.IsQualifiedName(id) {
			left := id.AsQualifiedName().Left
			return !element && ast.IsIdentifier(left) && x.imported(left, false)
		}
		if !element && x.imported(id, false) {
			return true
		}
		s := x.GetSymbolAtLocation(id)
		if s != nil && s.Flags()&ast.SymbolFlagsAlias != 0 {
			s = x.GetAliasedSymbol(s)
		}
		if s == nil || len(s.Declarations()) != 1 {
			return false
		}
		d := s.Declarations()[0]
		return ast.IsTypeAliasDeclaration(d) && len(d.TypeParameters()) == 0 && len(n.TypeArguments()) == 0 && sourceName(d).Path != "" && x.external(ctx, d.Type(), element)
	}
	return false
}

// The checker erases the intersection when a constituent is recovery
// any. Ask it about the explicit local type literal independently.
func (x *externalSource) extension(ctx context.Context, n *ast.Node) *checker.Type {
	if !ast.IsPropertyAccessExpression(n) || x.err != nil {
		return nil
	}
	if x.err = x.charge(); x.err != nil {
		return nil
	}
	if s := x.GetSymbolAtLocation(n.Name()); s != nil && len(s.Declarations()) == 1 {
		d := s.Declarations()[0]
		if !ast.IsPropertySignatureDeclaration(d) || d.Type() == nil || !ast.IsIntersectionTypeNode(d.Type()) ||
			sourceName(d).Path == "" || conflictingReceiver(x.Checker, n) {
			return nil
		}
		var local *checker.Type
		for _, part := range d.Type().AsIntersectionTypeNode().Types.Nodes {
			if ast.IsTypeLiteralNode(part) && local == nil {
				local = x.GetTypeFromTypeNode(part)
			} else if !x.external(ctx, part, false) {
				return nil
			}
		}
		return local
	}
	if base := x.extension(ctx, n.Expression()); base != nil {
		if sym := x.GetPropertyOfType(base, n.Name().Text()); sym != nil && sym.Flags()&ast.SymbolFlagsOptional == 0 {
			return x.GetTypeOfPropertyOfType(base, n.Name().Text())
		}
	}
	return nil
}

type MissingMember struct {
	Owner, Binding pkg.Location
	Composite      bool
}

// +spec=An absent property is evidence only for an unambiguous source
// receiver. Open index signatures and incomplete bases cannot prove absence.
// +link=component://docs/frontend/typescript.md#可见性与类型关系
func (b *Batch) missingMember(c *checker.Checker, site pkg.MemberSite, recv, name *ast.Node) (bool, error) {
	if b.Expressions == nil || !ast.IsIdentifier(recv) || !ast.IsPropertyAccessExpression(name.Parent) || ast.IsAssignmentTarget(name.Parent) {
		return false, nil
	}
	if err := b.charge(); err != nil {
		return false, err
	}
	d := uniqueValueDeclaration(c.GetSymbolAtLocation(recv))
	if d == nil || !(ast.IsParameterDeclaration(d) || ast.IsVariableDeclaration(d) || ast.IsBindingElement(d)) || !ast.IsIdentifier(d.Name()) {
		return false, nil
	}
	t := readType(c, recv)
	if t != nil && ast.IsOptionalChainRoot(name.Parent) && c.IsNullableType(t) {
		t = c.GetNonNullableType(t)
	}
	if t == nil || c.IsNullableType(t) || !stableReceiver(c, t, recv) || conflictingReceiver(c, recv) {
		return false, nil
	}
	proof := MissingMember{Binding: sourceName(d)}
	if proof.Binding.Path != site.Path {
		return false, nil
	}
	if t.IsUnion() {
		var err error
		call := ast.IsCallExpression(name.Parent.Parent) && name.Parent.Parent.Expression() == name.Parent
		proof.Composite, err = b.unresolvedUnion(c, t, site.Name, call)
		if err != nil || !proof.Composite {
			return false, err
		}
	} else {
		owner := closedDeclaration(c, t)
		if owner == nil || ast.IsTypeLiteralNode(owner) || c.GetSymbolAtLocation(name) != nil || c.GetPropertyOfType(t, site.Name) != nil {
			return false, nil
		}
		proof.Owner = sourceName(owner)
		if proof.Owner.Path == "" {
			return false, nil
		}
	}
	if b.Missing == nil {
		b.Missing = map[pkg.MemberSite]MissingMember{}
	}
	b.Missing[site] = proof
	return true, nil
}

func closedDeclaration(c *checker.Checker, t *checker.Type) *ast.Node {
	if t.Symbol() == nil || len(t.Symbol().Declarations()) != 1 || len(c.GetIndexInfosOfType(t)) != 0 {
		return nil
	}
	owner := t.Symbol().Declarations()[0]
	if !ast.IsTypeLiteralNode(owner) {
		if t.ObjectFlags()&checker.ObjectFlagsClassOrInterface == 0 || !(ast.IsClassDeclaration(owner) || ast.IsInterfaceDeclaration(owner)) || len(ast.GetExtendsHeritageClauseElements(owner)) != 0 {
			return nil
		}
	}
	file := ast.GetSourceFileOfNode(owner)
	if file == nil || !strings.HasPrefix(file.FileName().AsString(), "/src/") || len(file.Diagnostics()) != 0 || HasBindingError(file, owner) {
		return nil
	}
	return owner
}

// A complete union may lack a common member, or a call may have several
// different method declarations. Neither authorizes fallback by name.
func (b *Batch) unresolvedUnion(c *checker.Checker, t *checker.Type, name string, call bool) (bool, error) {
	var first *ast.Node
	absent, distinct := false, false
	for _, part := range t.Types() {
		if err := b.charge(); err != nil {
			return false, err
		}
		if part.Flags()&checker.TypeFlagsLiteral != 0 && part.Flags()&checker.TypeFlagsEnumLike == 0 {
			// A string literal such as "null" still contributes its own
			// library type. Never discard it as a nullish constituent.
			if !bundledSymbol(c.GetApparentType(part).Symbol()) {
				return false, nil
			}
		} else if closedDeclaration(c, part) == nil {
			return false, nil
		}
		sym := c.GetPropertyOfType(part, name)
		if sym == nil {
			absent = true
			continue
		}
		if !call {
			continue
		}
		roots := c.GetRootSymbols(sym)
		if len(roots) != 1 || len(roots[0].Declarations()) != 1 {
			return false, nil
		}
		decl := roots[0].Declarations()[0]
		if first != nil && first != decl {
			distinct = true
		}
		first = decl
	}
	return absent || distinct, nil
}
