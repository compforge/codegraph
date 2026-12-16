package python

import (
	"path"
	"strings"

	"github.com/compforge/codegraph/internal/analysis"
)

// ModuleIndex includes known Python roots and submodules of this snapshot.
type ModuleIndex map[string]bool

func NewModuleIndex(files map[string]analysis.Facts) ModuleIndex {
	roots := ModuleIndex{}
	for p, f := range files {
		if f.Gitlink != "" {
			root, _, _ := strings.Cut(p, "/")
			roots[root] = true
		}
		if f.Language == "python" {
			roots[strings.TrimSuffix(path.Base(p), ".py")] = true
			for dir := path.Dir(p); dir != "."; dir = path.Dir(dir) {
				roots[path.Base(dir)] = true
			}
		}
	}
	return roots
}

func (s ModuleIndex) IsExternal(name string, hasProject bool) bool {
	root, _, _ := strings.Cut(name, ".")
	return hasProject && !s[root]
}
