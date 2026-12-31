package python

import (
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/compforge/codegraph/internal/ir"
)

func (Adapter) ImportPaths(f ir.Facts, imp ir.Import, lookup ir.ModuleLookup) []string {
	module := strings.TrimLeft(imp.ModuleName(), ".")
	bases := importRoots(f.Path, module, imp.Relative, lookup)
	relativePath := strings.ReplaceAll(module, ".", "/")
	var paths []string
	for _, base := range bases {
		name := path.Join(base, relativePath)
		paths = appendModule(paths, name)
		// from package import child may name a submodule or an exported value.
		// Keep both as candidates rather than assume package execution semantics.
		if imp.From != "" && imp.Path != imp.From {
			child := strings.TrimPrefix(imp.Path, imp.From+".")
			bareRelative := imp.Relative > 0 && strings.Trim(imp.From, ".") == ""
			if bareRelative {
				child = imp.Path
			}
			if imp.Form != ir.FormWildcard && (bareRelative || child != imp.Path) {
				paths = appendModule(paths, path.Join(name, child))
			}
		}
	}
	valid := paths[:0]
	for _, candidate := range paths {
		if fs.ValidPath(candidate) {
			valid = append(valid, candidate)
		}
	}
	if imp.Relative == 0 && !strings.Contains(module, ".") {
		if sibling := siblingModule(f.Path, module, valid, lookup); sibling != "" {
			return []string{sibling}
		}
	}
	return valid
}

func appendModule(paths []string, name string) []string {
	return append(paths, name+".py", name+".pyi", path.Join(name, "__init__.py"), path.Join(name, "__init__.pyi"))
}

func importRoots(importer, module string, relative int, lookup ir.ModuleLookup) []string {
	if relative > 0 {
		base := path.Dir(importer)
		for i := 1; i < relative; i++ {
			if base == "." {
				return nil
			}
			base = path.Dir(base)
		}
		return []string{base}
	}
	first, _, _ := strings.Cut(module, ".")
	bases := []string{"."}
	// A sibling test directory can import the project package. Only
	// the closest declared project can contribute these search roots.
	for dir := path.Dir(importer); ; dir = path.Dir(dir) {
		if m := lookup(path.Join(dir, "pyproject.toml")).Manifest; m != nil && m.Format == "pyproject" {
			for _, base := range []string{dir, path.Join(dir, "src")} {
				if !slices.Contains(bases, base) {
					bases = append(bases, base)
				}
			}
			break
		}
		if dir == "." {
			break
		}
	}
	// The importing file can anchor its own top-level package below a
	// source/SDK directory. This proposes layouts, not sys.path: keep
	// the snapshot-root candidate and never search unrelated files.
	for dir := path.Dir(importer); dir != "."; dir = path.Dir(dir) {
		if path.Base(dir) == first && !slices.Contains(bases, path.Dir(dir)) {
			bases = append(bases, path.Dir(dir))
		}
	}
	return bases
}

// +spec=`A standalone script can load a sibling as a top-level module. A package member needs an explicit relative import or a known search root.`
// +link=component://docs/frontend/python.md#语言能力与限制
func siblingModule(importer, module string, candidates []string, lookup ir.ModuleLookup) string {
	dir := path.Dir(importer)
	if dir == "." || module == "" || module == "__init__" {
		return ""
	}
	base := path.Join(dir, module)
	var target string
	for _, ext := range []string{".py", ".pyi"} {
		p := base + ext
		if lookup(p).Language != "python" {
			continue
		}
		if target != "" || p == importer {
			return ""
		}
		target = p
	}
	if target == "" || lookup(base).Gitlink {
		return ""
	}
	for _, init := range []string{"__init__.py", "__init__.pyi"} {
		if lookup(path.Join(dir, init)).Present {
			return ""
		}
		if lookup(path.Join(base, init)).Present {
			return ""
		}
	}
	// Do not shadow a declared layout or cross an opaque package boundary.
	for _, p := range candidates {
		if lookup(p).Present {
			return ""
		}
		if lookup(path.Dir(p)).Gitlink {
			return ""
		}
	}
	return target
}
