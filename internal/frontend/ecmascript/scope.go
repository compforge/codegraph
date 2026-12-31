package ecmascript

import (
	"maps"

	"github.com/compforge/codegraph/internal/compiler/analysis/module"
	"github.com/compforge/codegraph/internal/ir"
)

func Prepare(scope *ir.AnalysisScope, paths []string) {
	files := scope.Files
	resolver := NewModuleResolver(scope, ir.AdmittedModules(files))
	scope.Resolution.Imports = maps.Clone(scope.Resolution.Imports)
	if scope.Resolution.Imports == nil {
		scope.Resolution.Imports = make(map[ir.ImportKey]ir.ImportResolution)
	}
	for _, p := range paths {
		f := files[p]
		module.ResolveImports(f, scope.Resolution, resolver.Resolve)
		env := Environment(f, scope.Resolution.Owner(p).TypeScriptDeclarations)
		scope.Resolution.External[p] = env.ExternalUses(*scope, f, resolver.IsExternal)
	}
}
