package ecmascript

import (
	"io/fs"
	"path"
	"strings"

	"github.com/compforge/codegraph/internal/analysis"
)

func (Adapter) ImportPaths(f analysis.Facts, imp analysis.Import, files map[string]analysis.Facts) []string {
	var paths []string
	if !strings.HasPrefix(imp.Path, "./") && !strings.HasPrefix(imp.Path, "../") {
		return nil
	}
	name := path.Join(path.Dir(f.Path), imp.Path)
	paths = append(paths, name)
	// A TypeScript import can spell the emitted JavaScript path. Never
	// replace an existing source or an explicit caller resolution.
	if _, present := files[name]; !present && (f.Language == "typescript" || f.Language == "tsx") {
		base := strings.TrimSuffix(name, path.Ext(name))
		switch path.Ext(name) {
		case ".js":
			paths = append(paths, base+".ts", base+".tsx")
		case ".mjs":
			paths = append(paths, base+".mts")
		case ".cjs":
			paths = append(paths, base+".cts")
		}
	}
	if path.Ext(name) == "" {
		for _, ext := range []string{".ts", ".tsx", ".js", ".jsx", ".mts", ".cts", ".mjs", ".cjs"} {
			paths = append(paths, name+ext, path.Join(name, "index"+ext))
		}
	}
	valid := paths[:0]
	for _, candidate := range paths {
		if fs.ValidPath(candidate) {
			valid = append(valid, candidate)
		}
	}
	return valid
}
