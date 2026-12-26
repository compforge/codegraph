package language

import (
	"maps"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/internal/language/adapters/ecmascript"
	"github.com/compforge/codegraph/internal/language/adapters/golang"
	"github.com/compforge/codegraph/internal/language/adapters/python"
	"github.com/compforge/codegraph/internal/language/module"
)

// Prepare attaches snapshot-specific binding decisions without changing cached facts.
func Prepare(scope ir.BuildScope, plan ir.AnalysisPlan) (ir.BuildScope, []ir.Gap) {
	var gaps []ir.Gap
	scope.Resolution, gaps = golang.ManifestResolution(scope)
	if plan.StructureOnly {
		return scope, gaps
	}
	packages := golang.NewPackageIndex(scope.Files)
	py := python.NewModuleIndex(scope.Files)
	js := ecmascript.NewModuleResolver(func(path string) (string, bool) {
		f, ok := scope.Files[path]
		return f.Language, ok
	})
	for _, f := range scope.Files {
		if f.ImportConfig != nil || f.Manifest != nil {
			js.AddImportConfig(f)
		}
	}
	scope.Resolution.Imports = maps.Clone(scope.Resolution.Imports)
	if scope.Resolution.Imports == nil {
		scope.Resolution.Imports = map[ir.ImportKey]ir.ImportResolution{}
	}
	scope.Resolution.External = make(map[string]ir.ExternalUses)
	var projected map[string]ir.Facts
	for p, f := range scope.Files {
		switch f.Language {
		case "go":
			// A declaration in a different file can shadow a predeclared
			// name. Only that projection needs a private reference table.
			if refs := packages.References(f, scope.Resolution); len(refs) > len(f.References) {
				if projected == nil {
					projected = maps.Clone(scope.Files)
				}
				f.References = refs
				projected[p] = f
			}
			if len(f.Imports) > 0 {
				scope.Resolution.External[p] = packages.ExternalUses(f, scope.Resolution)
			}
		case "javascript", "typescript", "tsx":
			module.ResolveImports(f, scope.Resolution, js.Resolve)
			env := ecmascript.Environment(f, scope.Resolution.TypeScriptDeclarations)
			scope.Resolution.External[p] = env.ExternalUses(scope, f, js.IsExternal)
		case "python":
			scope.Resolution.External[p] = python.Environment().ExternalUses(scope, f, py.IsExternal)
		}
	}
	if projected != nil {
		scope.Files = projected
	}
	return scope, gaps
}
