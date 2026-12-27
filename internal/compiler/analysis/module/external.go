package module

import (
	"path"
	"slices"
	"strings"

	"github.com/compforge/codegraph/internal/compiler/ir"
	"github.com/compforge/codegraph/pkg"
)

func hasManifest(scope ir.BuildScope, f ir.Facts, manifest string) bool {
	owner := scope.Resolution.Owner(f.Path)

	for dir := path.Dir(f.Path); ; dir = path.Dir(dir) {
		if scope.Files[path.Join(dir, manifest)].Manifest != nil {
			return true
		}
		if dir == owner.Root {
			return slices.Contains(owner.Manifests, path.Join(dir, manifest))
		}
		if dir == "." {
			return false
		}
	}
}

// Environment describes names visible in one document. The adapter
// scopes its declarations before module resolution checks shadowing.
// +link=component://docs/compiler/README.md#语义环境
type Environment struct {
	Globals  map[string]pkg.DeclarationBinding
	Modules  map[string]map[string]pkg.DeclarationBinding
	Manifest string
	Builtin  func(string, ir.BindingSpace) bool
}

type externalUses struct {
	ir.ExternalImports
	forwarded   map[ir.ImportSite]ir.ExternalSymbol
	lexical     *ir.SymbolTable
	environment Environment
}

func (env Environment) ExternalUses(scope ir.BuildScope, f ir.Facts, isExternal func(string, bool) bool) ir.ExternalUses {
	project := hasManifest(scope, f, env.Manifest)
	ext := externalUses{ExternalImports: ir.ExternalImports{}, lexical: f.Lexical, environment: env}
	for i, imp := range f.Imports {
		if _, mapped := scope.Resolution.Import(f, imp); mapped || imp.Form == ir.FormDynamic || imp.Relative > 0 {
			continue
		}
		name := imp.Path
		if imp.From != "" {
			name = imp.From
		}
		if name == "" || strings.HasPrefix(name, ".") {
			continue
		}
		declared := env.Modules[name] != nil
		if isExternal(name, project || declared) {
			ext.ExternalImports[i] = true
		}
	}
	return &ext
}

func (e externalUses) forwardedOrigin(site ir.ImportSite, space ir.BindingSpace, query bool) pkg.TargetOrigin {
	symbol, ok := e.forwarded[site]
	if !ok {
		return pkg.OriginUnknown
	}
	b := e.environment.Modules[symbol.Module][symbol.Name]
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
	globals := e.environment.Globals
	if e.lexical == nil || len(e.ExternalImports) == 0 && !builtin && globals == nil && len(e.forwarded) == 0 {
		return pkg.OriginUnknown
	}
	visible := e.lexical.LookupIn(name, span, space)
	if len(visible) == 0 && builtin && (space != ir.TypeSpace || !e.lexical.TypeParameterAt(name, span)) {
		return pkg.OriginBuiltin
	}
	if globals != nil && receiver == "" && len(visible) == 0 {
		b := globals[name]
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

func (e externalUses) CallOrigin(c ir.Call) pkg.TargetOrigin {
	if c.CalleeExpression.End != 0 || c.ComputedReceiver {
		return pkg.OriginUnknown
	}
	origin := e.origin(c.Name, c.Receiver, c.Span, ir.ValueSpace, false)
	if globals := e.environment.Globals; globals != nil && origin == pkg.OriginExternal && c.Receiver == "" && len(e.lexical.Lookup(c.Name, c.Span)) == 0 {
		if b := globals[c.Name]; b.Call == "" && b.Construct == "" {
			return pkg.OriginUnknown
		}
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
	if r.ComputedReceiver || r.Member && r.Receiver == "" {
		return pkg.OriginUnknown
	}
	return e.origin(r.Name, r.Receiver, r.Span, r.Space().Root(r.Receiver), r.TypeQuery)
}

func (e externalUses) TypeRelationOrigin(h ir.TypeRelation) pkg.TargetOrigin {
	return e.origin(h.Name, h.Module, h.Span, h.Space.Root(h.Module), false)
}

// +spec=Only a proven external import supplies an opaque receiver.
// +link=component://docs/compiler/README.md#语义环境
func (v *valueResolver) externalType(f ir.Facts, expr ir.ValueExpr, space ir.BindingSpace) bool {
	external := v.graph.Scope.Resolution.External[f.Path]
	if external == nil {
		return false
	}
	if item, ok := f.Lexical.InlineImport(expr.Input); ok {
		return external.Import(item.Import)
	}
	name := expr.Name
	if expr.Qualifier != "" {
		name, _, _ = strings.Cut(expr.Qualifier, ".")
	}
	i, ok := v.importBinding(f, name, expr.Input, space.Root(expr.Qualifier))
	return ok && external.Import(i)
}

func (v *valueResolver) importBinding(f ir.Facts, name string, at ir.Span, space ir.BindingSpace) (int, bool) {
	bindings := v.namespaces.VisibleBindings(f, name, at, space)
	if len(bindings) != 1 || bindings[0].Kind != "import" {
		return 0, false
	}
	return bindings[0].Item.Import, true
}
