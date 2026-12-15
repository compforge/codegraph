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
	packages := golang.NewImportScope(scope.Files)
	modules := module.NewImportScope(scope.Files)
	scope.Files = maps.Clone(scope.Files)
	for p, f := range scope.Files {
		switch f.Language {
		case "go":
			if len(f.Imports) == 0 {
				continue
			}
			f.External = packages.ExternalUses(f, scope.Resolution)
		case "javascript", "typescript", "tsx":
			f.External = modules.ExternalUses(f, scope.Resolution, ecmascript.Builtin)
		case "python":
			f.External = modules.ExternalUses(f, scope.Resolution, python.Builtin)
		}
		scope.Files[p] = f
	}
	return scope, gaps
}
