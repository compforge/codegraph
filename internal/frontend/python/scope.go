package python

import "github.com/compforge/codegraph/internal/ir"

func Prepare(scope *ir.AnalysisScope, paths []string) {
	lookup := ir.AdmittedModules(scope.Files)
	for _, p := range paths {
		scope.Resolution.External[p] = Environment().ExternalUses(*scope, scope.Files[p], func(imp ir.Import, project bool) bool {
			return project && !localModule(p, imp, paths, lookup)
		})
	}
}
