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
}

func dependencyFile(file *ast.SourceFile) bool {
	return file != nil && file.IsDeclarationFile && strings.HasPrefix(file.FileName(), "/node_modules/")
}

// +spec=Check the identifier at its exact location and in its requested
// namespace. Local declarations, aliases and recovery symbols stay unresolved.
// +link=component://docs/languages.md#声明环境
func dependencyName(c *checker.Checker, n *ast.Node, space ir.BindingSpace) bool {
	s := c.GetSymbolAtLocation(n)
	if s == nil || s.Flags&ast.SymbolFlagsAlias != 0 || len(s.Declarations) == 0 {
		return false
	}
	switch space {
	case ir.ValueSpace:
		if s.Flags&ast.SymbolFlagsValue == 0 {
			return false
		}
	case ir.TypeSpace:
		if s.Flags&ast.SymbolFlagsType == 0 {
			return false
		}
	case ir.NamespaceSpace:
		if s.Flags&ast.SymbolFlagsNamespace == 0 {
			return false
		}
	default:
		return false
	}
	variables := 0
	for _, d := range s.Declarations {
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

// +spec=Ambient var declarations can merge across dependency files, including
// a namespace of the same name. Require the identical resolved object type
// on every variable, since the checker can recover using just the first one.
// +link=component://docs/languages.md#声明环境
func sameAmbientVariable(c *checker.Checker, symbol *ast.Symbol) bool {
	if symbol.Flags&ast.SymbolFlagsVariable == 0 {
		return false
	}
	var common *checker.Type
	for _, d := range symbol.Declarations {
		file := ast.GetSourceFileOfNode(d)
		if !dependencyFile(file) {
			return false
		}
		if ast.IsModuleDeclaration(d) {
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
// +link=component://docs/languages.md#声明环境
func (b *Batch) optionalDependency(c *checker.Checker, site pkg.MemberSite, recv, name *ast.Node, t *checker.Type, sym *ast.Symbol) (pkg.ReceiverType, bool) {
	read := b.PropertyUses[site] == pkg.Reads
	if !read && len(b.summaries) == 0 || c.GetNonNullableType(t).IsUnion() {
		return pkg.ReceiverType{}, false
	}
	roots := c.GetRootSymbols(sym)
	if len(roots) != 1 || len(roots[0].Declarations) != 1 {
		return pkg.ReceiverType{}, false
	}
	d := roots[0].Declarations[0]
	file := ast.GetSourceFileOfNode(d)
	if !dependencyFile(file) || HasBindingError(file, d) {
		return pkg.ReceiverType{}, false
	}
	if len(b.summaries) > 0 && strings.HasPrefix(file.FileName(), "/node_modules/.codegraph/") && ast.IsPropertySignatureDeclaration(d) {
		call := name.Parent.Parent
		invoked := call != nil && ast.IsCallExpression(call) && call.Expression() == name.Parent && ast.IsOptionalChainRoot(call)
		if invoked {
			sig := c.GetResolvedSignature(call)
			invoked = sig != nil && sig.Declaration() == d.Type() && consistentArguments(c, call, sig)
		}
		return pkg.ReceiverType{MemberOrigin: pkg.OriginExternal, Method: invoked}, true
	}
	if !read || sym.CheckFlags&(ast.CheckFlagsMapped|ast.CheckFlagsSynthetic) != 0 ||
		!(ast.IsPropertySignatureDeclaration(d) || ast.IsPropertyDeclaration(d)) || !ast.HasQuestionToken(d) || !stableReceiver(c, t, recv) {
		return pkg.ReceiverType{}, false
	}
	return pkg.ReceiverType{MemberOrigin: pkg.OriginExternal}, true
}
