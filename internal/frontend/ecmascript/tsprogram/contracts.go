package tsprogram

import (
	"context"
	"strings"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/checker"
	"github.com/buke/typescript-go-internal/v7/pkg/scanner"

	"github.com/compforge/codegraph/pkg"
)

func checkContracts(ctx context.Context, c *checker.Checker, sf *ast.SourceFile, path string, impl *ast.Node, wanted map[pkg.MemberSite]bool, out map[pkg.MemberSite]pkg.ReceiverType) {
	name := impl.Name()
	if !ast.IsIdentifier(name) && !ast.IsStringLiteralLike(name) || ast.HasSyntacticModifier(impl, ast.ModifierFlagsPrivate) {
		return
	}
	site := pkg.MemberSite{Path: path, Name: name.Text(), StartByte: scanner.GetTokenPosOfNode(name, sf, false), EndByte: name.End()}
	check := func(base *ast.Node) {
		token := ast.GetHeritageClauseElementName(base)
		if ast.IsPropertyAccessExpression(token) {
			token = token.Name()
		} else if ast.IsQualifiedName(token) {
			token = token.AsQualifiedName().Right
		}
		site.ReceiverStartByte = scanner.GetTokenPosOfNode(token, sf, false)
		site.ReceiverEndByte = token.End()
		if !wanted[site] {
			return
		}
		if loc := contractMethod(ctx, c, impl, base); loc.Path != "" {
			out[site] = pkg.ReceiverType{Member: loc, Method: true}
		}
	}
	if base := ast.GetClassExtendsHeritageElement(impl.Parent); base != nil {
		check(base)
	}
	if !ast.HasSyntacticModifier(impl, ast.ModifierFlagsStatic) {
		for _, base := range ast.GetImplementsHeritageClauseElements(impl.Parent) {
			check(base)
		}
	}
}

// +spec=Compare against the property of the applied heritage type. Only
// the declaration identity comes from the root symbol.
// +why=A missing sibling member can invalidate the class without changing
// this method's signature or the substitution inherited from a base.
// +link=component://docs/frontend/typescript.md#方法契约
func contractMethod(ctx context.Context, c *checker.Checker, impl, base *ast.Node) pkg.Location {
	name := impl.Name()
	sym := c.GetSymbolAtLocation(name)
	if sym == nil || len(sym.Declarations()) != 1 || sym.Declarations()[0] != impl {
		return pkg.Location{}
	}
	parent := c.GetTypeAtLocation(base)
	static := ast.HasSyntacticModifier(impl, ast.ModifierFlagsStatic)
	if static {
		parent = c.GetTypeAtLocation(ast.GetHeritageClauseElementName(base))
	}
	if parent.Symbol() == nil || len(parent.Symbol().Declarations()) != 1 {
		return pkg.Location{}
	}
	member := c.GetPropertyOfType(parent, name.Text())
	if member == nil {
		return pkg.Location{}
	}
	roots := c.GetRootSymbols(member)
	if len(roots) != 1 || len(roots[0].Declarations()) != 1 {
		return pkg.Location{}
	}
	decl := roots[0].Declarations()[0]
	if !ast.IsMethodDeclaration(decl) && !ast.IsMethodSignatureDeclaration(decl) || decl.Parent == impl.Parent ||
		ast.HasSyntacticModifier(decl, ast.ModifierFlagsPrivate) ||
		static != ast.HasSyntacticModifier(decl, ast.ModifierFlagsStatic) ||
		ast.HasSyntacticModifier(impl, ast.ModifierFlagsProtected) && !ast.HasSyntacticModifier(decl, ast.ModifierFlagsProtected) ||
		ast.HasQuestionToken(impl) && !ast.HasQuestionToken(decl) {
		return pkg.Location{}
	}
	source := c.GetTypeAtLocation(name)
	target := c.GetTypeOfPropertyOfType(parent, name.Text())
	if target == nil || !c.IsTypeAssignableTo(source, target) {
		return pkg.Location{}
	}
	if !knownMethod(ctx, c, source) || !knownMethod(ctx, c, target) {
		return pkg.Location{}
	}
	return sourceName(decl)
}

// +why=SDK error recovery can turn an unresolved argument into an
// assignable any, even inside the instantiated parameters or result.
func knownMethod(ctx context.Context, c *checker.Checker, t *checker.Type) bool {
	sigs := c.GetCallSignatures(c.GetNonNullableType(t))
	if len(sigs) != 1 {
		return false
	}
	var pending []*checker.Type
	addSignature := func(sig *checker.Signature) {
		pending = append(pending, c.GetReturnTypeOfSignature(sig))
		if self := sig.ThisParameter(); self != nil {
			pending = append(pending, c.GetTypeOfSymbol(self))
		}
		for _, p := range sig.Parameters() {
			pending = append(pending, c.GetTypeOfSymbol(p))
		}
		pending = append(pending, sig.TypeParameters()...)
	}
	addSignature(sigs[0])
	expanded := map[*ast.Symbol]bool{}
	seen := map[*checker.Type]bool{}
	for len(pending) > 0 {
		t := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if ctx.Err() != nil || t.Flags()&checker.TypeFlagsAny != 0 {
			return false
		}
		if seen[t] {
			continue
		}
		seen[t] = true
		pending = append(pending, t.Alias().TypeArguments()...)
		switch {
		case t.IsTypeParameter():
			if constraint := c.GetConstraintOfTypeParameter(t); constraint != nil {
				pending = append(pending, constraint)
			}
		case t.IsUnion() || t.IsIntersection():
			pending = append(pending, t.Types()...)
		case t.Flags()&checker.TypeFlagsObject != 0:
			if t.ObjectFlags()&checker.ObjectFlagsReference != 0 {
				pending = append(pending, c.GetTypeArguments(t)...)
			}
			// Inspect applied arguments on every occurrence but expand a recursive
			// source shape only once. Library declaration graphs stay opaque.
			sym := t.Symbol()
			if sym == nil || expanded[sym] || len(sym.Declarations()) == 0 {
				continue
			}
			expanded[sym] = true
			file := ast.GetSourceFileOfNode(sym.Declarations()[0])
			if file == nil || !strings.HasPrefix(file.FileName().AsString(), "/src/") {
				continue
			}
			for _, prop := range c.GetPropertiesOfType(t) {
				pending = append(pending, c.GetTypeOfSymbol(prop))
			}
			for _, sig := range c.GetCallSignatures(t) {
				addSignature(sig)
			}
			for _, idx := range c.GetIndexInfosOfType(t) {
				pending = append(pending, idx.ValueType())
			}
		}
	}
	return true
}
