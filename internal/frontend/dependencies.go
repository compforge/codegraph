package frontend

import (
	"context"
	"path"
	"slices"
	"strings"

	"github.com/compforge/codegraph/internal/frontend/ecmascript"
	"github.com/compforge/codegraph/internal/frontend/golang"
	"github.com/compforge/codegraph/internal/frontend/python"
	"github.com/compforge/codegraph/internal/ir"
)

// Dependencies proposes inputs to the next compilation. Only the compiler
// turns an admitted candidate into a binding or a published relation.
type Dependencies struct {
	lookup                   ir.ModuleLookup
	directory                func(string) []string
	resolution               ir.ResolutionContext
	js                       ecmascript.ModuleResolver
	configured               map[string]bool
	packages                 map[string]bool
	waiting                  map[string]map[string]bool
	goImporters, jsImporters []string
}

func NewDependencies(lookup ir.ModuleLookup, directory func(string) []string, resolution ir.ResolutionContext) *Dependencies {
	js := ecmascript.NewModuleResolver(func(name string) (string, bool) {
		file := lookup(name)
		return file.Language, file.Present
	})
	return &Dependencies{lookup: lookup, directory: directory, resolution: resolution, js: js,
		configured: make(map[string]bool), packages: make(map[string]bool), waiting: make(map[string]map[string]bool)}
}

// Configure returns the added paths and importers affected by this wave.
// Rejected metadata releases its waiters too. A project mapping can also
// resolve earlier imports outside the manifest's own directory.
func (d *Dependencies) Configure(files map[string]ir.Facts, added []string) []string {
	var modules []string
	var jsChanged bool
	var retry []string
	js := ecmascript.Adapter{}
	for _, name := range added {
		f := files[name]
		if len(f.Imports) > 0 {
			switch {
			case f.Language == "go":
				d.goImporters = append(d.goImporters, name)
			case js.Compatible(f.Language):
				d.jsImporters = append(d.jsImporters, name)
			}
		}
		if !IsManifest(name) {
			continue
		}
		for importer := range d.waiting[name] {
			retry = append(retry, importer)
		}
		delete(d.waiting, name)
		d.configured[name] = true
		if f.Language == "gomod" {
			modules = append(modules, name)
		}
		if d.js.AddImportConfig(f) {
			jsChanged = true
		}
	}
	if len(modules) > 0 {
		scope := ir.AnalysisScope{Files: files, Resolution: d.resolution}
		golang.ConfigureModules(&scope, modules)
		d.resolution = scope.Resolution
		retry = append(retry, d.goImporters...)
	}
	if jsChanged {
		retry = append(retry, d.jsImporters...)
	}
	if len(retry) == 0 {
		return added
	}
	retry = append(retry, added...)
	slices.Sort(retry)
	return slices.Compact(retry)
}

// Dependency identifies a proposed input and, for a direct import, the
// source occurrence that can be matched to compiler feedback.
type Dependency struct {
	Path   string
	Import *ir.Import
}

// +spec=Follow static IR imports and caller overrides, including explicit
// empty resolutions. Await project metadata before selecting source paths.
// +link=component://docs/analysis.md#按静态导入补充文档
func (d *Dependencies) Visit(ctx context.Context, f ir.Facts, demand ir.ImportDemand, visit func(Dependency)) error {
	add := func(name string) { visit(Dependency{Path: name}) }
	ready := func(dir, config string) bool { return d.ready(f.Path, dir, config, add) }
	dir := path.Dir(f.Path)
	py, js := python.Adapter{}, ecmascript.Adapter{}
	var policy modulePaths
	switch {
	case f.Language == "go":
		d.goPackage(dir, strings.HasSuffix(f.Path, "_test.go"), add)
		if !ready(dir, "go.mod") {
			return nil
		}
		for i, imp := range f.Imports {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !demand.Includes(i) {
				continue
			}
			if target, ok := d.resolution.GoImportDir(imp.Path); ok && ready(target, "go.mod") {
				d.goPackage(target, false, func(name string) { visit(Dependency{Path: name, Import: &f.Imports[i]}) })
			}
		}
		return nil
	case py.Compatible(f.Language):
		for _, init := range []string{"__init__.py", "__init__.pyi"} {
			add(path.Join(dir, init))
		}
		if !ready(dir, "pyproject.toml") {
			return nil
		}
		policy = py
	case js.Compatible(f.Language):
		ts := ready(dir, "tsconfig.json")
		pkg := ready(dir, "package.json")
		if !ts || !pkg {
			return nil
		}
		policy = js
	default:
		return nil
	}
	for i, imp := range f.Imports {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !demand.Includes(i) || imp.Form == ir.FormDynamic {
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
				visit(Dependency{Path: name, Import: &f.Imports[i]})
			}
		}
	}
	return ctx.Err()
}

type modulePaths interface {
	Compatible(string) bool
	ImportPaths(ir.Facts, ir.Import, ir.ModuleLookup) []string
}

func (d *Dependencies) ready(importer, dir, config string, add func(string)) bool {
	for {
		name := path.Join(dir, config)
		if d.lookup(name).Present {
			if d.configured[name] {
				return true
			}
			if d.waiting[name] == nil {
				d.waiting[name] = make(map[string]bool)
			}
			d.waiting[name][importer] = true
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
