package module

import (
	"github.com/compforge/codegraph/internal/compiler/ir"
	"github.com/compforge/codegraph/pkg"
)

// +spec=Only a unique external name with a declaration in this build can
// supply a forwarded contract. Keep the local module and its source items.
// +link=component://docs/compiler/analysis.md#模块导出表
func (e *externalUses) bindForwarded(item ir.ModuleItem, binding ir.ExportBinding) bool {
	if e.environment.Modules == nil || binding.Boundary != ir.ExportExternal || len(binding.External) == 0 {
		return false
	}
	origin := binding.External[0]
	for _, other := range binding.External[1:] {
		if other.Module != origin.Module || other.Name != origin.Name {
			return false
		}
		origin.TypeOnly = origin.TypeOnly && other.TypeOnly
	}
	origin.TypeOnly = origin.TypeOnly || item.Binding.TypeOnly
	b, ok := e.environment.Modules[origin.Module][origin.Name]
	if !ok || b.Type == "" && b.Value == "" {
		return false
	}
	if e.forwarded == nil {
		e.forwarded = make(map[ir.ImportSite]ir.ExternalSymbol)
	}
	e.forwarded[item.Site] = origin
	return true
}

// ExternalValue resolves a value for a language adapter.
// +spec=Only a visible external import or an unshadowed ambient name can
// introduce a library type. Snapshot-local targets always win.
// +link=component://docs/frontend/typescript.md#声明环境
func ExternalValue(resolution ir.ResolutionContext, f ir.Facts, name, qualifier string, at ir.Span) pkg.DeclarationBinding {
	e, ok := resolution.External[f.Path].(*externalUses)
	if !ok || f.Lexical == nil || name == "" {
		return pkg.DeclarationBinding{}
	}

	root := name
	if qualifier != "" {
		root = qualifier
	}
	site, imported := f.Lexical.ImportAt(root, at, ir.ValueSpace)
	if imported {
		if symbol, ok := e.forwarded[site]; ok && qualifier == "" && !symbol.TypeOnly {
			return e.environment.Modules[symbol.Module][symbol.Name]
		}
		if !e.Import(site.Import) {
			return pkg.DeclarationBinding{}
		}
		imp := f.Imports[site.Import]
		b := imp.Bindings[site.Binding]
		if b.TypeOnly || (b.Form == ir.FormNamespace) != (qualifier != "") {
			return pkg.DeclarationBinding{}
		}
		if b.Form != ir.FormNamespace {
			name = b.Name
		}
		return e.environment.Modules[imp.Path][name]
	}
	if qualifier != "" || len(f.Lexical.LookupIn(name, at, ir.ValueSpace)) != 0 {
		return pkg.DeclarationBinding{}
	}
	return e.environment.Globals[name]
}
