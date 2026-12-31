package python

import (
	"path"
	"slices"
	"strings"

	"github.com/compforge/codegraph/internal/ir"
)

// +spec=A missing child of a visible Python root stays unresolved. A file
// under an unrelated search root cannot make an external import local.
// +link=component://docs/frontend/python.md#模块与导入
func localModule(importer string, imp ir.Import, paths []string, lookup ir.ModuleLookup) bool {
	module := imp.ModuleName()
	first, _, dotted := strings.Cut(module, ".")
	target := strings.ReplaceAll(imp.Path, ".", "/")
	for _, base := range importRoots(importer, module, 0, lookup) {
		root := path.Join(base, first)
		if lookup(root+".py").Language == "python" || lookup(root+".pyi").Language == "python" {
			return true
		}
		// The unit's sorted documents include nested namespace portions
		// even when there is no package initializer.
		prefix := root + "/"
		if i, _ := slices.BinarySearch(paths, prefix); i < len(paths) && strings.HasPrefix(paths[i], prefix) {
			return true
		}
		// A from-import can reach a gitlink at the child itself.
		for dir := path.Join(base, target); dir != "."; dir = path.Dir(dir) {
			if lookup(dir).Gitlink {
				return true
			}
		}
	}
	return !dotted && siblingModule(importer, module, nil, lookup) != ""
}
