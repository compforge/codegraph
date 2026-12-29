package tsprogram

import (
	"strings"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/checker"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// NameUse links a lexical lookup to its reference binding in this build.
type NameUse struct {
	Binding int
	Space   ir.BindingSpace
	Callee  bool
}

func dependencyFile(file *ast.SourceFile) bool {
	return file != nil && file.IsDeclarationFile && strings.HasPrefix(file.FileName().AsString(), "/node_modules/")
}

// +spec=Check the identifier at its exact location and in its requested
// namespace. A global import alias and its target must both come from
// dependencies. Type-only aliases cannot establish a runtime value.
// +link=component://docs/frontend/typescript.md#声明环境
func dependencyName(c *checker.Checker, n *ast.Node, space ir.BindingSpace) bool {
	s := c.GetSymbolAtLocation(n)
	if s != nil && s.Flags()&ast.SymbolFlagsAlias != 0 {
		if !dependencyDeclaration(s) || !ast.IsImportEqualsDeclaration(s.Declarations()[0]) {
			return false
		}
		if space == ir.ValueSpace && c.GetTypeOnlyAliasDeclaration(s) != nil {
			return false
		}
		s = c.GetAliasedSymbol(s)
	}
	if s == nil || s.Flags()&ast.SymbolFlagsAlias != 0 || len(s.Declarations()) == 0 {
		return false
	}
	switch space {
	case ir.ValueSpace:
		if s.Flags()&ast.SymbolFlagsValue == 0 {
			return false
		}
	case ir.TypeSpace:
		if s.Flags()&ast.SymbolFlagsType == 0 {
			return false
		}
	case ir.NamespaceSpace:
		if s.Flags()&ast.SymbolFlagsNamespace == 0 {
			return false
		}
	default:
		return false
	}
	variables := 0
	for _, d := range s.Declarations() {
		file := ast.GetSourceFileOfNode(d)
		if !dependencyFile(file) || HasBindingError(file, d) {
			return false
		}
		if ast.IsVariableDeclaration(d) {
			variables++
		}
	}
	return variables < 2 || sameAmbientVariable(c, s)
}

// +spec=Check the requested namespace export independently of its
// global alias. An invocation also needs a matching external signature.
// +link=component://docs/frontend/typescript.md#声明环境
func (b *Batch) namespaceExport(c *checker.Checker, recv, name *ast.Node) (pkg.ReceiverType, bool) {
	if len(b.Queries.Names) == 0 || !ast.IsIdentifier(recv) {
		return pkg.ReceiverType{}, false
	}
	use, ok := b.Queries.Names[sourceToken(recv)]
	if !ok {
		return pkg.ReceiverType{}, false
	}
	s := c.GetSymbolAtLocation(recv)
	if s == nil || s.Flags()&ast.SymbolFlagsAlias == 0 || !dependencyName(c, recv, use.Space) ||
		c.GetAliasedSymbol(s).Flags()&ast.SymbolFlagsModule == 0 {
		return pkg.ReceiverType{}, false
	}
	access := name.Parent
	space := ir.ValueSpace
	if ast.IsQualifiedName(access) && !ast.IsPartOfTypeQuery(access) {
		space = ir.TypeSpace
	}
	if !dependencyName(c, name, space) {
		return pkg.ReceiverType{}, false
	}
	return pkg.ReceiverType{MemberOrigin: pkg.OriginExternal, Method: dependencyInvocation(c, access)}, true
}

// +spec=Match the invocation kind as well as the arguments. The checker
// can recover a new expression with a call signature.
// +link=component://docs/frontend/typescript.md#声明环境
func dependencyInvocation(c *checker.Checker, expr *ast.Node) bool {
	call := expr.Parent
	if !(ast.IsNewExpression(call) || ast.IsCallExpression(call)) || call.Expression() != expr {
		return false
	}
	sig := c.GetResolvedSignature(call)
	if sig == nil || sig.Declaration() == nil {
		return false
	}
	d := sig.Declaration()
	construct := ast.IsConstructSignatureDeclaration(d) || ast.IsConstructorDeclaration(d) || ast.IsConstructorTypeNode(d)
	if ast.IsNewExpression(call) != construct {
		return false
	}
	file := ast.GetSourceFileOfNode(d)
	return dependencyFile(file) && !HasBindingError(file, d) &&
		len(call.TypeArguments()) <= len(d.TypeParameters()) && consistentArguments(c, call, sig)
}

// +spec=Ambient var declarations can merge across dependency files, including
// an interface or namespace of the same name. Check every variable's object
// type since the checker can recover using just the first declaration.
// +link=component://docs/frontend/typescript.md#声明环境
func sameAmbientVariable(c *checker.Checker, symbol *ast.Symbol) bool {
	if symbol.Flags()&ast.SymbolFlagsVariable == 0 {
		return false
	}
	var common *checker.Type
	for _, d := range symbol.Declarations() {
		file := ast.GetSourceFileOfNode(d)
		if !dependencyFile(file) {
			return false
		}
		if ast.IsModuleDeclaration(d) || ast.IsInterfaceDeclaration(d) {
			continue
		}
		if !ast.IsVariableDeclaration(d) || ast.IsBlockOrCatchScoped(d) || d.Initializer() != nil || d.Type() == nil {
			return false
		}
		t := c.GetTypeFromTypeNode(d.Type())
		if t.Flags()&checker.TypeFlagsObject == 0 || common != nil && common != t {
			return false
		}
		common = t
	}
	return common != nil && c.GetTypeOfSymbol(symbol) == common
}

// +spec=One optional dependency property can establish a read. Dispatch
// requires a generated callback signature and a matching optional invocation.
// +link=component://docs/frontend/typescript.md#声明环境
func (b *Batch) optionalDependency(c *checker.Checker, site pkg.MemberSite, recv, name *ast.Node, t *checker.Type, sym *ast.Symbol) (pkg.ReceiverType, bool) {
	read := b.PropertyUses[site] == pkg.Reads
	if !read && len(b.Queries.summaries) == 0 || c.GetNonNullableType(t).IsUnion() {
		return pkg.ReceiverType{}, false
	}
	roots := c.GetRootSymbols(sym)
	if len(roots) != 1 || len(roots[0].Declarations()) != 1 {
		return pkg.ReceiverType{}, false
	}
	d := roots[0].Declarations()[0]
	file := ast.GetSourceFileOfNode(d)
	if !dependencyFile(file) || HasBindingError(file, d) {
		return pkg.ReceiverType{}, false
	}
	if len(b.Queries.summaries) > 0 && strings.HasPrefix(file.FileName().AsString(), "/node_modules/.codegraph/") && ast.IsPropertySignatureDeclaration(d) {
		call := name.Parent.Parent
		invoked := call != nil && ast.IsCallExpression(call) && call.Expression() == name.Parent && ast.IsOptionalChainRoot(call)
		if invoked {
			sig := c.GetResolvedSignature(call)
			invoked = sig != nil && sig.Declaration() == d.Type() && consistentArguments(c, call, sig)
		}
		return pkg.ReceiverType{MemberOrigin: pkg.OriginExternal, Method: invoked}, true
	}
	if !read || !optionalPropertyOrigin(sym, d) || !stableReceiver(c, t, recv) {
		return pkg.ReceiverType{}, false
	}
	return pkg.ReceiverType{MemberOrigin: pkg.OriginExternal}, true
}
