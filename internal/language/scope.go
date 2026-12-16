package language

import (
	"maps"

	"github.com/compforge/codegraph/internal/analysis"
	"github.com/compforge/codegraph/internal/language/adapters/ecmascript"
	"github.com/compforge/codegraph/internal/language/adapters/golang"
	"github.com/compforge/codegraph/internal/language/adapters/python"
	"github.com/compforge/codegraph/internal/language/module"
)

// Prepare attaches snapshot-specific binding decisions without changing cached facts.
func Prepare(scope analysis.BuildScope) (analysis.BuildScope, []analysis.Gap) {
	var gaps []analysis.Gap
	scope.Resolution, gaps = golang.ManifestResolution(scope)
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
		scope.Resolution.Imports = map[analysis.ImportKey]analysis.ImportResolution{}
	}
	scope.Files = maps.Clone(scope.Files)
	for p, f := range scope.Files {
		switch f.Language {
		case "go":
			if len(f.Imports) == 0 {
				continue
			}
			f.External = packages.ExternalUses(f, scope.Resolution)
		case "javascript", "typescript", "tsx":
			module.ResolveImports(f, scope.Resolution, js.Resolve)
			f.External = module.ExternalUses(scope, f, "package.json", ecmascript.Builtin, js.IsExternal)
		case "python":
			f.External = module.ExternalUses(scope, f, "pyproject.toml", python.Builtin, py.IsExternal)
		}
		scope.Files[p] = f
	}
	return scope, gaps
}
