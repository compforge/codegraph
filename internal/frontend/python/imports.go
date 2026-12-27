package python

import (
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

func (Adapter) ImportPaths(f ir.Facts, imp ir.Import, files map[string]ir.Facts) []string {
	var paths []string
	module := imp.Path
	if imp.From != "" {
		module = imp.From
	}
	bases := []string{"."}
	base := "."
	if imp.Relative > 0 {
		base = path.Dir(f.Path)
		for i := 1; i < imp.Relative; i++ {
			if base == "." {
				return nil
			}
			base = path.Dir(base)
		}
	}
	module = strings.TrimLeft(module, ".")
	if imp.Relative > 0 {
		bases = []string{base}
	} else {
		// A sibling test directory can import the project package. Only
		// the closest declared project can contribute these search roots.
		for dir := path.Dir(f.Path); ; dir = path.Dir(dir) {
			if m := files[path.Join(dir, "pyproject.toml")].Manifest; m != nil && m.Format == "pyproject" {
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
		first, _, _ := strings.Cut(module, ".")
		for dir := path.Dir(f.Path); dir != "."; dir = path.Dir(dir) {
			if path.Base(dir) == first && !slices.Contains(bases, path.Dir(dir)) {
				bases = append(bases, path.Dir(dir))
			}
		}
	}
	for _, base := range bases {
		name := path.Join(base, strings.ReplaceAll(module, ".", "/"))
		paths = append(paths, name+".py", name+".pyi", path.Join(name, "__init__.py"), path.Join(name, "__init__.pyi"))
		// from package import child may name a submodule or an exported value.
		// Keep both as candidates rather than assume package execution semantics.
		if imp.From != "" && imp.Path != imp.From {
			child := strings.TrimPrefix(imp.Path, imp.From+".")
			bareRelative := imp.Relative > 0 && strings.Trim(imp.From, ".") == ""
			if bareRelative {
				child = imp.Path
			}
			if imp.Form != ir.FormWildcard && (bareRelative || child != imp.Path) {
				paths = append(paths, path.Join(name, child)+".py", path.Join(name, child, "__init__.py"))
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
		if sibling := siblingModule(f.Path, module, valid, files); sibling != "" {
			return []string{sibling}
		}
	}
	return valid
}

// +spec=`A standalone script can load a sibling as a top-level module. A package member needs an explicit relative import or a known search root.`
// +link=component://docs/frontend/python.md#语言能力与限制
func siblingModule(importer, module string, candidates []string, files map[string]ir.Facts) string {
	dir := path.Dir(importer)
	if dir == "." || module == "" || module == "__init__" {
		return ""
	}
	base := path.Join(dir, module)
	var target string
	for _, ext := range []string{".py", ".pyi"} {
		p := base + ext
		if files[p].Language != "python" {
			continue
		}
		if target != "" || p == importer {
			return ""
		}
		target = p
	}
	if target == "" || files[base].Gitlink != "" {
		return ""
	}
	for _, init := range []string{"__init__.py", "__init__.pyi"} {
		if _, ok := files[path.Join(dir, init)]; ok {
			return ""
		}
		if _, ok := files[path.Join(base, init)]; ok {
			return ""
		}
	}
	// Do not shadow a declared layout or cross an opaque package boundary.
	for _, p := range candidates {
		if _, ok := files[p]; ok {
			return ""
		}
		if files[path.Dir(p)].Gitlink != "" {
			return ""
		}
	}
	return target
}
