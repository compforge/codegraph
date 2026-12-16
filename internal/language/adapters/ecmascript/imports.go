package ecmascript

import (
	"io/fs"
	"path"
	"strings"

	"github.com/compforge/codegraph/internal/analysis"
)

// +spec=The specifiers . and .. denote directories even when the directory name has a file extension.
// +link=component://docs/languages.md
func (Adapter) ImportPaths(f analysis.Facts, imp analysis.Import, files map[string]analysis.Facts) []string {
	directory := imp.Path == "." || imp.Path == ".."
	if !directory && !strings.HasPrefix(imp.Path, "./") && !strings.HasPrefix(imp.Path, "../") {
		return nil
	}
	name := path.Join(path.Dir(f.Path), imp.Path)
	_, present := files[name]
	return sourcePaths(name, directory, !present && (f.Language == "typescript" || f.Language == "tsx"))
}

func sourcePaths(name string, directory, typescript bool) []string {
	var paths []string
	if !directory {
		paths = append(paths, name)
		// A TypeScript import can spell the emitted JavaScript path. Never
		// replace an existing source or an explicit caller resolution.
		if typescript {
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
	}
	if directory || path.Ext(name) == "" {
		for _, ext := range []string{".ts", ".tsx", ".js", ".jsx", ".mts", ".cts", ".mjs", ".cjs"} {
			if !directory {
				paths = append(paths, name+ext)
			}
			paths = append(paths, path.Join(name, "index"+ext))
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
