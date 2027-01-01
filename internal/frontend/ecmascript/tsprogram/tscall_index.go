package tsprogram

import (
	"slices"
	"strings"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/checker"
	"github.com/buke/typescript-go-internal/v7/pkg/tspath"

	"github.com/compforge/codegraph/pkg"
)

// PropertyProof supplements the default provider's declaration location.
type PropertyProof uint8

const (
	IndexRead PropertyProof = iota + 1
	MergedProperty
	DirectProperty
)

// +spec=A merged interface still owns a unique direct property. Inherited
// properties and declarations from different receiver types stay constrained.
// +link=component://docs/frontend/typescript.md#可见性与类型关系
func (b *Batch) recordProperty(c *checker.Checker, site pkg.MemberSite, result pkg.ReceiverType, recv, name *ast.Node) error {
	var proof PropertyProof
	switch {
	case result.MemberOrigin == pkg.OriginBuiltin && !result.Method:
		t := c.GetTypeAtLocation(recv)
		if !indexedRead(c, t, name, c.GetPropertyOfType(t, site.Name)) {
			return nil
		}
		proof = IndexRead
	case result.Member.Path != "":
		if b.PropertyUses[site] == pkg.Reads && b.Queries.InlineReturns != nil {
			field, err := b.returnedUpdate(c, site, recv, result.Member)
			if err != nil {
				return err
			}
			if field.Path != "" {
				b.Evidence[site] = MemberEvidence{Declaration: field}
				return nil
			}
		}
		var err error
		proof, err = b.directProperty(c, site, recv, name, result.Member)
		if err != nil || proof == 0 {
			return err
		}
	default:
		return nil
	}
	if b.Properties == nil {
		b.Properties = make(map[pkg.MemberSite]PropertyProof)
	}
	b.Properties[site] = proof
	return nil
}

func missingKeyDomain(t *checker.Type) bool {
	alias := t.Alias()
	if !bundledSymbol(alias.Symbol()) || alias.Symbol().Name() != "Record" {
		return false
	}
	args := alias.TypeArguments()
	return len(args) == 2 && args[0].Flags()&checker.TypeFlagsAnyOrUnknown != 0
}

// +spec=An index signature can explain a read without a named declaration.
// A finite mapped key has a synthetic symbol. An open index has none.
// +link=component://docs/compiler/analysis.md#索引签名
func indexedRead(c *checker.Checker, t *checker.Type, name *ast.Node, sym *ast.Symbol) bool {
	if !ast.IsPropertyAccessExpression(name.Parent) && !ast.IsElementAccessExpression(name.Parent) ||
		ast.IsAssignmentTarget(name.Parent) || ast.IsDeleteExpression(name.Parent.Parent) {
		return false
	}
	// A recovered Record<Missing, T> can have a string index even though
	// the key domain is unknown. Keep ordinary open string aliases.
	if missingKeyDomain(t) {
		return false
	}
	if sym != nil {
		if len(sym.Declarations()) == 1 && ast.IsIndexSignatureDeclaration(sym.Declarations()[0]) {
			return c.GetStringIndexType(c.GetNonNullableType(t)) != nil
		}
		return sym.CheckFlags()&ast.CheckFlagsMapped != 0 &&
			sym.CheckFlags()&ast.CheckFlagsPartial == 0 && len(sym.Declarations()) == 0
	}
	t = c.GetNonNullableType(t)
	return t.Flags()&checker.TypeFlagsAnyOrUnknown == 0 && c.GetStringIndexType(t) != nil
}

// +spec=Recovery any is not a key type. Only an opaque package key
// permits a conditional read from a single open string index.
// +link=component://docs/frontend/typescript.md#索引签名
func validIndexKey(c *checker.Checker, access *ast.Node) bool {
	table := c.GetNonNullableType(c.GetTypeAtLocation(access.Expression()))
	if missingKeyDomain(table) {
		return false
	}
	key := ast.SkipParentheses(access.AsElementAccessExpression().ArgumentExpression)
	if ast.IsIdentifier(key) {
		if s := c.GetSymbolAtLocation(key); s != nil && s.ValueDeclaration() != nil {
			root := ast.GetRootDeclaration(s.ValueDeclaration())
			if ast.IsVariableDeclaration(root) && ast.IsVariableDeclarationList(root.Parent) && ast.IsForOfStatement(root.Parent.Parent) {
				source := ast.SkipParentheses(root.Parent.Parent.AsForInOrOfStatement().Expression)
				if ast.IsCallExpression(source) {
					sig := c.GetResolvedSignature(source)
					if sig == nil || len(source.Arguments()) < sig.MinArgumentCount() {
						return false
					}
				}
			}
		}
	}
	if ast.IsElementAccessExpression(key) {
		// An opaque intermediate read does not establish that a key exists.
		inner := key.AsElementAccessExpression().ArgumentExpression
		if c.GetTypeAtLocation(inner).Flags()&checker.TypeFlagsAnyOrUnknown != 0 {
			return false
		}
	}
	keyType := c.GetTypeAtLocation(key)
	if keyType.Flags()&checker.TypeFlagsAnyOrUnknown == 0 {
		return true
	}
	infos := c.GetIndexInfosOfType(table)
	return len(infos) == 1 && infos[0].KeyType() == c.GetStringType() && len(c.GetPropertiesOfType(table)) == 0 &&
		keyType.Flags()&checker.TypeFlagsAny != 0 && opaqueKey(c, key)
}

func opaqueKey(c *checker.Checker, n *ast.Node) bool {
	var member string
	if ast.IsPropertyAccessExpression(n) {
		member, n = n.Name().Text(), ast.SkipParentheses(n.Expression())
	}
	if !ast.IsIdentifier(n) {
		return false
	}
	s := c.GetSymbolAtLocation(n)
	if s == nil || len(s.Declarations()) != 1 {
		return false
	}
	if s.Flags()&ast.SymbolFlagsAlias != 0 {
		return packageAlias(c, s) && !ast.IsTypeOnlyImportDeclaration(s.Declarations()[0])
	}
	decl := s.Declarations()[0]
	if !ast.IsParameterDeclaration(decl) && !ast.IsVariableDeclaration(decl) || decl.Type() == nil || !ast.IsTypeReferenceNode(decl.Type()) {
		return false
	}
	bound := c.GetSymbolAtLocation(decl.Type().AsTypeReferenceNode().TypeName)
	if packageAlias(c, bound) {
		return true
	}
	if member == "" || bound == nil {
		return false
	}
	if bound.Flags()&ast.SymbolFlagsAlias != 0 {
		bound = c.GetAliasedSymbol(bound)
	}
	if bound == nil || len(bound.Declarations()) != 1 || !ast.IsInterfaceDeclaration(bound.Declarations()[0]) {
		return false
	}
	bases := ast.GetExtendsHeritageClauseElements(bound.Declarations()[0])
	if len(bases) != 1 || len(bases[0].TypeArguments()) != 2 {
		return false
	}
	first := bases[0].TypeArguments()[0]
	if !ast.IsTypeReferenceNode(first) || !packageAlias(c, c.GetSymbolAtLocation(first.AsTypeReferenceNode().TypeName)) {
		return false
	}
	utility := c.GetSymbolAtLocation(ast.GetHeritageClauseElementName(bases[0]))
	if !bundledSymbol(utility) {
		return false
	}
	if utility.Name() != "Pick" && utility.Name() != "Omit" {
		return false
	}
	// A missing package erases the base, but the checker still exposes
	// the type argument supplied to the local interface at this use.
	keys := c.GetTypeFromTypeNode(bases[0].TypeArguments()[1])
	if keys.IsTypeParameter() {
		t := c.GetTypeAtLocation(n)
		if t.Symbol() != bound || t.ObjectFlags()&checker.ObjectFlagsReference == 0 {
			return false
		}
		i := slices.Index(c.GetLocalTypeParametersOfClassOrInterfaceOrTypeAlias(bound), keys)
		args := c.GetTypeArguments(t)
		if i < 0 || i >= len(args) {
			return false
		}
		keys = args[i]
	}
	match := false
	for _, k := range keys.Distributed() {
		if !k.IsStringLiteral() {
			return false
		}
		match = match || checker.GetPropertyNameFromType(k) == member
	}
	return match == (utility.Name() == "Pick")
}

func packageAlias(c *checker.Checker, s *ast.Symbol) bool {
	if s == nil || s.Flags()&ast.SymbolFlagsAlias == 0 || len(s.Declarations()) != 1 {
		return false
	}
	if resolved := c.GetAliasedSymbol(s); resolved != nil && len(resolved.Declarations()) != 0 {
		return false
	}
	imp := ast.FindAncestorKind(s.Declarations()[0], ast.KindImportDeclaration)
	if imp == nil {
		return false
	}
	spec := ast.GetExternalModuleName(imp)
	if spec == nil || !ast.IsStringLiteralLike(spec) {
		return false
	}
	name := spec.Text()
	return name != "" && !tspath.IsExternalModuleNameRelative(name) && !strings.HasPrefix(name, "@/") && !strings.HasPrefix(name, "#")
}
