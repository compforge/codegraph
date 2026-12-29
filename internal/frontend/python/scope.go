package python

import "github.com/compforge/codegraph/internal/ir"

func Prepare(scope *ir.AnalysisScope, paths []string) {
	modules := NewModuleIndex(scope.Files)
	for _, p := range paths {
		scope.Resolution.External[p] = Environment().ExternalUses(*scope, scope.Files[p], modules.IsExternal)
	}
}
