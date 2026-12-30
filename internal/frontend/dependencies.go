package frontend

import (
	"context"
	"path"
	"strings"

	"github.com/compforge/codegraph/internal/frontend/ecmascript"
	"github.com/compforge/codegraph/internal/frontend/golang"
	"github.com/compforge/codegraph/internal/frontend/python"
	"github.com/compforge/codegraph/internal/ir"
)

// Dependencies proposes inputs to the next compilation. Only the compiler
// turns an admitted candidate into a binding or a published relation.
type Dependencies struct {
	lookup     ir.ModuleLookup
	directory  func(string) []string
	resolution ir.ResolutionContext
	js         ecmascript.ModuleResolver
	configured map[string]bool
	packages   map[string]bool
}

func NewDependencies(lookup ir.ModuleLookup, directory func(string) []string, resolution ir.ResolutionContext) *Dependencies {
	js := ecmascript.NewModuleResolver(func(name string) (string, bool) {
		file := lookup(name)
		return file.Language, file.Present
	})
	return &Dependencies{lookup: lookup, directory: directory, resolution: resolution, js: js,
		configured: make(map[string]bool), packages: make(map[string]bool)}
}

// Configure makes newly admitted metadata available to earlier importers.
// A rejected or malformed configuration also ends the wait for that path.
func (d *Dependencies) Configure(files map[string]ir.Facts, added []string) bool {
	var modules []string
	changed := false
	for _, name := range added {
		if !IsManifest(name) {
			continue
		}
		changed = true
		d.configured[name] = true
		f := files[name]
		if f.Language == "gomod" {
			modules = append(modules, name)
		}
		d.js.AddImportConfig(f)
	}
	if len(modules) > 0 {
		scope := ir.AnalysisScope{Files: files, Resolution: d.resolution}
		golang.ConfigureModules(&scope, modules)
		d.resolution = scope.Resolution
	}
	return changed
}

// +spec=Follow static IR imports and caller overrides, including explicit
// empty resolutions. Await project metadata before selecting source paths.
// +link=component://docs/analysis.md#按静态导入补充文档
func (d *Dependencies) Visit(ctx context.Context, f ir.Facts, add func(string)) error {
	dir := path.Dir(f.Path)
	py, js := python.Adapter{}, ecmascript.Adapter{}
	var policy modulePaths
	switch {
	case f.Language == "go":
		d.goPackage(dir, strings.HasSuffix(f.Path, "_test.go"), add)
		if !d.ready(dir, "go.mod", add) {
			return nil
		}
		for _, imp := range f.Imports {
			if err := ctx.Err(); err != nil {
				return err
			}
			if target, ok := d.resolution.GoImportDir(imp.Path); ok && d.ready(target, "go.mod", add) {
				d.goPackage(target, false, add)
			}
		}
		return nil
	case py.Compatible(f.Language):
		for _, init := range []string{"__init__.py", "__init__.pyi"} {
			add(path.Join(dir, init))
		}
		if !d.ready(dir, "pyproject.toml", add) {
			return nil
		}
		policy = py
	case js.Compatible(f.Language):
		ts := d.ready(dir, "tsconfig.json", add)
		pkg := d.ready(dir, "package.json", add)
		if !ts || !pkg {
			return nil
		}
		policy = js
	default:
		return nil
	}
	for _, imp := range f.Imports {
		if err := ctx.Err(); err != nil {
			return err
		}
		if imp.Form == ir.FormDynamic {
			continue
		}
		resolved, supplied := d.resolution.Import(f, imp)
		if !supplied && js.Compatible(f.Language) {
			resolved, supplied = d.js.Resolve(f.Path, imp.Path)
		}
		candidates := resolved.Targets
		if !supplied {
			candidates = policy.ImportPaths(f, imp, d.lookup)
		}
		for _, name := range candidates {
			if target := d.lookup(name); target.Present && policy.Compatible(target.Language) {
				add(name)
			}
		}
	}
	return ctx.Err()
}

type modulePaths interface {
	Compatible(string) bool
	ImportPaths(ir.Facts, ir.Import, ir.ModuleLookup) []string
}

func (d *Dependencies) ready(dir, config string, add func(string)) bool {
	for {
		name := path.Join(dir, config)
		if d.lookup(name).Present {
			if d.configured[name] {
				return true
			}
			add(name)
			return false
		}
		if dir == "." {
			return true
		}
		dir = path.Dir(dir)
	}
}

// A package can have many importers and many files. Enumerate its directory
// once and only widen to test siblings for an explicit test root.
func (d *Dependencies) goPackage(dir string, tests bool, add func(string)) {
	if withTests, seen := d.packages[dir]; seen && (withTests || !tests) {
		return
	}
	d.packages[dir] = tests
	for _, name := range d.directory(dir) {
		if (tests || !strings.HasSuffix(name, "_test.go")) && Detect(name) == "go" {
			add(name)
		}
	}
}
