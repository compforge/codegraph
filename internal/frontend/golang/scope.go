package golang

import (
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/compforge/codegraph/internal/frontend/syntax"
	"github.com/compforge/codegraph/internal/ir"
)

func Prepare(scope *ir.AnalysisScope, paths []string) {
	packages := newPackageLookup(scope)
	var projected map[string]ir.Facts
	for _, p := range paths {
		f := scope.Files[p]
		// A sibling declaration can shadow a predeclared name. Only
		// affected snapshots need a private reference table.
		if refs := packages.references(f); len(refs) > len(f.References) {
			if projected == nil {
				projected = maps.Clone(scope.Files)
			}
			f.References = refs
			// Restored predeclared uses can supply new callee references.
			f.Calls = slices.Clone(f.Calls)
			syntax.LinkCallees(&f)
			projected[p] = f
		}
		if len(f.Imports) > 0 {
			scope.Resolution.External[p] = packages.externalUses(f)
		}
	}
	if projected != nil {
		scope.Files = projected
	}
}

// Before import binding there are no package roots or import edges.
// Keep the answers local to Prepare, including empty directory lookups.
// +link=component://docs/frontend/go.md#声明与组织
type packageLookup struct {
	scope       *ir.AnalysisScope
	directories map[string]packageDirectory
}

func newPackageLookup(scope *ir.AnalysisScope) packageLookup {
	return packageLookup{scope: scope, directories: make(map[string]packageDirectory)}
}

type packageDirectory struct {
	names   []string
	shadows map[shadowName]bool
}

type shadowName struct {
	pkg, name string
	tests     bool
}

func (packages packageLookup) directory(dir string) packageDirectory {
	if result, ok := packages.directories[dir]; ok {
		return result
	}
	var result packageDirectory
	for p := range packages.scope.DocumentsIn(dir) {
		f := packages.scope.Files[p]
		if f.Language != "go" || f.Package == "" {
			continue
		}
		tests := strings.HasSuffix(p, "_test.go")
		if !tests && !slices.Contains(result.names, f.Package) {
			result.names = append(result.names, f.Package)
		}
		if f.Predeclared == nil {
			continue
		}
		for _, i := range f.Predeclared.Shadows {
			if result.shadows == nil {
				result.shadows = make(map[shadowName]bool)
			}
			result.shadows[shadowName{f.Package, f.Declarations[i].Name, tests}] = true
		}
	}
	packages.directories[dir] = result
	return result
}

// +spec=Retain potentially shadowed predeclared names for the SDK without
// counting every use of int or nil as a repository lookup. Do not append
// into a shared extraction slice when new package documents arrive.
func (packages packageLookup) references(f Facts) []Reference {
	if f.Predeclared == nil || len(f.Predeclared.Uses) == 0 {
		return f.References
	}
	imports := map[string]bool{}
	for _, imp := range f.Imports {
		if imp.Alias != "" {
			imports[imp.Alias] = true
			continue
		}
		if dir, ok := packages.scope.Resolution.GoImportDir(imp.Path); ok {
			for _, name := range packages.directory(dir).names {
				imports[name] = true
			}
		}
	}
	refs := slices.Clip(f.References)
	shadows := packages.directory(path.Dir(f.Path)).shadows
	tests := strings.HasSuffix(f.Path, "_test.go")
	for _, r := range f.Predeclared.Uses {
		key := shadowName{pkg: f.Package, name: r.Name}
		if imports[r.Name] || shadows[key] || tests && shadows[shadowName{pkg: f.Package, name: r.Name, tests: true}] {
			refs = append(refs, r)
		}
	}
	return refs
}
