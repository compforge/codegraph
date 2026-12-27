package golang

import (
	"maps"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

func Prepare(scope *ir.BuildScope, paths []string) {
	packages := NewPackageIndex(scope.Files)
	var projected map[string]ir.Facts
	for _, p := range paths {
		f := scope.Files[p]
		// A sibling declaration can shadow a predeclared name. Only
		// affected snapshots need a private reference table.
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
	}
	if projected != nil {
		scope.Files = projected
	}
}
