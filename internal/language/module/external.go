package module

import (
	"path"
	"strings"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

func hasManifest(files map[string]ir.Facts, f ir.Facts, manifest string) bool {
	for dir := path.Dir(f.Path); ; dir = path.Dir(dir) {
		if files[path.Join(dir, manifest)].Manifest != nil {
			return true
		}
		if dir == "." {
			return false
		}
	}
}

// Environment describes the language defaults shared by name resolution
// and inference. Project membership and shadowing belong to each build.
// +link=component://docs/compiler.md#语义环境
type Environment struct {
	Declarations *pkg.TypeScriptDeclarations
	Manifest     string
	Builtin      func(string, ir.BindingSpace) bool
	Library      ir.Library
}

type externalUses struct {
	ir.ExternalImports
	// Without a manifest a package name alone cannot suppress import
	// diagnostics. Keep it separate until module targets are available.
	unclassified ir.ExternalImports
	forwarded    map[ir.ImportSite]ir.ExternalSymbol
	lexical      *ir.SymbolTable
	environment  Environment
	values       *ir.ValueFlow
	receivers    map[ir.Span]ir.Span
}

func (env Environment) ExternalUses(scope ir.BuildScope, f ir.Facts, isExternal func(string, bool) bool) ir.ExternalUses {
	if d := env.Declarations; d != nil && d.Root != "" && d.Root != "." && !strings.HasPrefix(f.Path, d.Root+"/") {
		env.Declarations = nil
	}
	project := hasManifest(scope.Files, f, env.Manifest)
	ext := externalUses{ExternalImports: ir.ExternalImports{}, lexical: f.Lexical, environment: env, values: f.Values, receivers: f.MemberReceivers}
	for i, imp := range f.Imports {
		if _, mapped := scope.Resolution.Import(f, imp); mapped || imp.Dynamic || imp.Relative > 0 {
			continue
		}
		name := imp.Path
		if imp.From != "" {
			name = imp.From
		}
		if name == "" || strings.HasPrefix(name, ".") {
			continue
		}
		declared := env.Declarations != nil && env.Declarations.Modules[name] != nil
		if isExternal(name, project || declared) {
			ext.ExternalImports[i] = true
		} else if !project && isExternal(name, true) {
			if ext.unclassified == nil {
				ext.unclassified = ir.ExternalImports{}
			}
			ext.unclassified[i] = true
		}
	}
	return &ext
}

func (e externalUses) forwardedOrigin(site ir.ImportSite, space ir.BindingSpace, query bool) pkg.TargetOrigin {
	symbol, ok := e.forwarded[site]
	if !ok {
		return pkg.OriginUnknown
	}
	b := e.environment.Declarations.Modules[symbol.Module][symbol.Name]
	if space == ir.TypeSpace && b.Type != "" || space == ir.ValueSpace && (query || !symbol.TypeOnly) && b.Value != "" {
		return pkg.OriginExternal
	}
	return pkg.OriginUnknown
}

func (e externalUses) origin(name, receiver string, span ir.Span, space ir.BindingSpace, query bool) pkg.TargetOrigin {
	if receiver != "" {
		name, _, _ = strings.Cut(receiver, ".")
	}
	builtin := e.environment.Builtin(name, space)
	d := e.environment.Declarations
	if e.lexical == nil || len(e.ExternalImports) == 0 && !builtin && d == nil {
		return pkg.OriginUnknown
	}
	visible := e.lexical.LookupIn(name, span, space)
	if len(visible) == 0 && builtin && (space != ir.TypeSpace || !e.lexical.TypeParameterAt(name, span)) {
		return pkg.OriginBuiltin
	}
	if d != nil && receiver == "" && len(visible) == 0 {
		b := d.Globals[name]
		switch space {
		case ir.ValueSpace:
			if b.Value != "" {
				return pkg.OriginExternal
			}
		case ir.TypeSpace:
			if b.Type != "" && !e.lexical.TypeParameterAt(name, span) {
				return pkg.OriginExternal
			}
		case ir.NamespaceSpace:
			if b.Namespace {
				return pkg.OriginExternal
			}
		}
	}
	if len(visible) == 1 && visible[0].Kind == "import" {
		site := visible[0].Item
		if e.Import(site.Import) {
			return pkg.OriginExternal
		}
		if receiver == "" {
			return e.forwardedOrigin(site, space, query)
		}
	}
	return pkg.OriginUnknown
}

// +spec=A library call can yield a repository value. Keep the call itself
// external while admitting selectors on its result for type-directed lookup.
// +link=component://docs/analysis.md#库签名实例化
func (e externalUses) onLibraryResult(selector ir.Span) bool {
	if e.values == nil {
		return false
	}
	projected := false
	at := e.receivers[selector]
	for at.End > at.Start {
		expr := e.values.Values[at]
		switch expr.Op {
		case ir.IndexedValue, ir.ElementValue:
			projected = true
		case ir.MethodResult:
			if root := e.values.Values[expr.Input]; root.Op == ir.IntrinsicValue {
				result := e.environment.Library.Types[root.Intrinsic].Methods[expr.Name].Result()
				// A decoder owns the call, not arbitrary operations on its
				// result. Only inference can prove a particular key read.
				return result.IsDecodedData() || projected && wrappedBy(result, ir.ArrayLayer)
			}
			result := e.environment.Library.Layers[ir.ArrayLayer].Methods[expr.Name].Result()
			if result.Parameter.Model && len(result.Layers) == 0 {
				projected = true
			}
		case ir.AliasValue, ir.MemberValue:
		default:
			return false
		}
		if expr.Input.End <= expr.Input.Start || expr.Input.End-expr.Input.Start >= at.End-at.Start {
			break
		}
		at = expr.Input
	}
	return false
}

func (e externalUses) CallOrigin(c ir.Call) pkg.TargetOrigin {
	if c.CalleeExpression.End != 0 {
		return pkg.OriginUnknown
	}
	origin := e.origin(c.Name, c.Receiver, c.Span, ir.ValueSpace, false)
	if d := e.environment.Declarations; d != nil && origin == pkg.OriginExternal && c.Receiver == "" && len(e.lexical.Lookup(c.Name, c.Span)) == 0 {
		if b := d.Globals[c.Name]; b.Call == "" && b.Construct == "" {
			return pkg.OriginUnknown
		}
	}
	if origin.OutsideRepository() && e.onLibraryResult(c.NameSpan) {
		return pkg.OriginUnknown
	}
	return origin
}

func (e externalUses) ReferenceOrigin(r ir.Reference, _ bool) pkg.TargetOrigin {
	if item, ok := e.lexical.InlineImport(r.Span); ok {
		if e.Import(item.Import) {
			return pkg.OriginExternal
		}
		return e.forwardedOrigin(item, r.Space(), r.TypeQuery)
	}
	if r.BindingRoot != "" {
		return e.origin(r.BindingRoot, "", r.Span, r.Space(), r.TypeQuery)
	}
	if r.Member && r.Receiver == "" {
		return pkg.OriginUnknown
	}
	origin := e.origin(r.Name, r.Receiver, r.Span, r.Space().Root(r.Receiver), r.TypeQuery)
	if origin.OutsideRepository() && e.onLibraryResult(r.Span) {
		return pkg.OriginUnknown
	}
	return origin
}

func (e externalUses) TypeRelation(h ir.TypeRelation) bool {
	return e.origin(h.Name, h.Module, h.Span, h.Space.Root(h.Module), false).OutsideRepository()
}

// +spec=Only a proven external import supplies an opaque receiver. Unclassified
// imports can support an open index read, but cannot settle member ownership.
// +link=component://docs/compiler.md#语义环境
func (v *valueResolver) externalType(f ir.Facts, expr ir.ValueExpr, space ir.BindingSpace) bool {
	if f.External == nil {
		return false
	}
	if item, ok := f.Lexical.InlineImport(expr.Input); ok {
		return f.External.Import(item.Import)
	}
	name := expr.Name
	if expr.Qualifier != "" {
		name, _, _ = strings.Cut(expr.Qualifier, ".")
	}
	i, ok := v.importBinding(f, name, expr.Input, space.Root(expr.Qualifier))
	return ok && f.External.Import(i)
}

func (v *valueResolver) importBinding(f ir.Facts, name string, at ir.Span, space ir.BindingSpace) (int, bool) {
	bindings := v.namespaces.VisibleBindings(f, name, at, space)
	if len(bindings) != 1 || bindings[0].Kind != "import" {
		return 0, false
	}
	return bindings[0].Item.Import, true
}

func (v *valueResolver) unavailableImport(f ir.Facts, name string, at ir.Span, space ir.BindingSpace) bool {
	i, found := v.importBinding(f, name, at, space)
	if !found {
		return false
	}
	ext, ok := f.External.(*externalUses)
	if !ok || !ext.Import(i) {
		return ok && ext.unclassified[i] && len(v.namespaces.ModulePaths(f, f.Imports[i])) == 0
	}
	// +spec=A modeled import is not an opaque key. Wait for its actual
	// type, including any nullability or guard at the read.
	// +link=component://docs/analysis.md#索引签名
	if space == ir.TypeSpace {
		return !declarationType(externalDeclaration(f, name, "", at, typeDeclarations).Type).Known()
	}
	return !declarationType(externalDeclaration(f, name, "", at, valueDeclarations).Value).Known()
}
