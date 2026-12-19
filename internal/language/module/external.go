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

type externalUses struct {
	ir.ExternalImports
	// Without a manifest a package name alone cannot suppress import
	// diagnostics. Keep it separate until module targets are available.
	unclassified ir.ExternalImports
	lexical      *ir.SymbolTable
	builtin      func(string) bool
	values       *ir.ValueFlow
	library      ir.Library
	receivers    map[ir.Span]ir.Span
}

func ExternalUses(scope ir.BuildScope, f ir.Facts, manifest string, builtin func(string) bool, isExternal func(string, bool) bool, library ir.Library) ir.ExternalUses {
	project := hasManifest(scope.Files, f, manifest)
	ext := externalUses{ExternalImports: ir.ExternalImports{}, lexical: f.Lexical, builtin: builtin, values: f.Values, library: library, receivers: f.MemberReceivers}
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
		if isExternal(name, project) {
			ext.ExternalImports[i] = true
		} else if !project && isExternal(name, true) {
			if ext.unclassified == nil {
				ext.unclassified = ir.ExternalImports{}
			}
			ext.unclassified[i] = true
		}
	}
	return ext
}

func (e externalUses) origin(name, receiver string, span ir.Span, space ir.BindingSpace) pkg.TargetOrigin {
	if receiver != "" {
		name, _, _ = strings.Cut(receiver, ".")
	}
	if e.lexical == nil || len(e.ExternalImports) == 0 && !e.builtin(name) {
		return pkg.OriginUnknown
	}
	visible := e.lexical.LookupIn(name, span, space)
	if len(visible) == 0 && e.builtin(name) {
		return pkg.OriginBuiltin
	}
	if len(visible) == 1 && visible[0].Kind == "import" && e.Import(visible[0].Item.Import) {
		return pkg.OriginExternal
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
				result := e.library.Types[root.Intrinsic].Methods[expr.Name].Result()
				return projected && wrappedBy(result, ir.ArrayLayer)
			}
			result := e.library.Layers[ir.ArrayLayer].Methods[expr.Name].Result()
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
	origin := e.origin(c.Name, c.Receiver, c.Span, ir.ValueSpace)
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
		return pkg.OriginUnknown
	}
	if r.BindingRoot != "" {
		return e.origin(r.BindingRoot, "", r.Span, r.Space())
	}
	if r.Member && r.Receiver == "" {
		return pkg.OriginUnknown
	}
	origin := e.origin(r.Name, r.Receiver, r.Span, r.Space())
	if origin.OutsideRepository() && e.onLibraryResult(r.Span) {
		return pkg.OriginUnknown
	}
	return origin
}

func (e externalUses) TypeRelation(h ir.TypeRelation) bool {
	return e.origin(h.Name, h.Module, h.Span, h.Space).OutsideRepository()
}

func (v *valueResolver) unavailableImport(f ir.Facts, name string, at ir.Span, space ir.BindingSpace) bool {
	bindings := v.namespaces.VisibleBindings(f, name, at, space)
	if len(bindings) != 1 || bindings[0].Kind != "import" {
		return false
	}
	i := bindings[0].Item.Import
	ext, ok := f.External.(externalUses)
	return ok && (ext.Import(i) || ext.unclassified[i] && len(v.namespaces.ModulePaths(f, f.Imports[i])) == 0)
}
