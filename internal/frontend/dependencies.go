package frontend

import (
	"context"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/compforge/codegraph/internal/frontend/ecmascript"
	"github.com/compforge/codegraph/internal/frontend/python"
	"github.com/compforge/codegraph/internal/ir"
)

// Dependencies proposes inputs to the next compilation. Only the compiler
// turns an admitted candidate into a binding or a published relation.
type Dependencies struct {
	lookup                   ir.ModuleLookup
	directory                func(string) []string
	scope                    *ir.AnalysisScope
	unavailable              map[string]bool
	packages                 map[string]bool
	waiting                  map[string]map[string]bool
	goImporters, jsImporters []string
}

func NewDependencies(scope *ir.AnalysisScope, lookup ir.ModuleLookup, directory func(string) []string) *Dependencies {
	return &Dependencies{scope: scope, lookup: lookup, directory: directory,
		packages: make(map[string]bool), waiting: make(map[string]map[string]bool)}
}

// Revisit returns the added paths and importers affected by this wave.
// Rejected metadata releases its waiters too. A project mapping can also
// resolve earlier imports outside the manifest's own directory.
func (d *Dependencies) Revisit(added []string) []string {
	var goChanged, jsChanged bool
	var retry []string
	js := ecmascript.Adapter{}
	for _, name := range added {
		f, admitted := d.scope.Files[name]
		if len(f.Imports) > 0 {
			switch {
			case f.Language == "go":
				d.goImporters = append(d.goImporters, name)
			case js.Compatible(f.Language):
				d.jsImporters = append(d.jsImporters, name)
			}
		}
		if !admitted {
			if d.unavailable == nil {
				d.unavailable = make(map[string]bool)
			}
			d.unavailable[name] = true
		}
		if !IsManifest(name) {
			continue
		}
		for importer := range d.waiting[name] {
			retry = append(retry, importer)
		}
		delete(d.waiting, name)
		if cfg := f.ImportConfig; cfg != nil {
			switch cfg.Kind {
			case ir.GoModuleProvider:
				goChanged = true
			case ir.PackageProvider, ir.OutputProvider:
				jsChanged = true
			}
		}
	}
	// A failed or excluded read is evidence of its own. A different
	// importer may also have supplied a previously deferred document.
	maps.DeleteFunc(d.scope.Resolution.DeferredImports, func(_ ir.ImportID, name string) bool {
		_, admitted := d.scope.Files[name]
		return admitted || d.unavailable[name]
	})
	if goChanged {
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
	Import ir.ImportID
}

// +spec=Import demand determines deferral in both call directions. A source
// scanned for reverse references may still be absent from the semantic graph.
// +link=component://docs/ir/README.md#导入完整性
func (d *Dependencies) deferCandidate(site ir.ImportID, name string) {
	if _, admitted := d.scope.Files[name]; !admitted && !d.unavailable[name] {
		r := &d.scope.Resolution
		if r.DeferredImports == nil {
			r.DeferredImports = make(map[ir.ImportID]string)
		}
		r.DeferredImports[site] = name
	}
}

// +spec=Follow static IR imports and caller overrides, including explicit
// empty resolutions. Await project metadata before selecting source paths.
// +link=component://docs/analysis.md#按静态导入补充文档
func (d *Dependencies) Visit(ctx context.Context, f ir.Facts, demand ir.ImportDemand, visit func(Dependency)) error {
	add := func(name string) { visit(Dependency{Path: name}) }
	ready := func(dir, config string) bool { return d.ready(f.Path, dir, config, add) }
	deferred := d.scope.Resolution.DeferredImports
	if len(deferred) > 0 {
		for i := range f.Imports {
			delete(deferred, ir.ImportID{Path: f.Path, Ordinal: i})
		}
	}
	dir := path.Dir(f.Path)
	py, js := python.Adapter{}, ecmascript.Adapter{}
	var policy modulePaths
	var resolver ecmascript.ModuleResolver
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
			target, ok := d.scope.Resolution.GoImportDir(imp.Path)
			if !ok {
				continue
			}
			site := ir.ImportID{Path: f.Path, Ordinal: i}
			if !demand.Includes(i) {
				d.deferGoPackage(site, target)
				continue
			}
			if ready(target, "go.mod") {
				d.goPackage(target, false, func(name string) { visit(Dependency{Path: name, Import: site}) })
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
		resolver = ecmascript.NewModuleResolver(d.scope, d.lookup)
	default:
		return nil
	}
	for i, imp := range f.Imports {
		if err := ctx.Err(); err != nil {
			return err
		}
		if imp.Form == ir.FormDynamic {
			continue
		}
		resolved, supplied := d.scope.Resolution.Import(f, imp)
		if !supplied && js.Compatible(f.Language) {
			resolved, supplied = resolver.Resolve(f.Path, imp.Path)
		}
		candidates := resolved.Targets
		if !supplied {
			candidates = policy.ImportPaths(f, imp, d.lookup)
		}
		for _, name := range candidates {
			if target := d.lookup(name); target.Present && policy.Compatible(target.Language) {
				site := ir.ImportID{Path: f.Path, Ordinal: i}
				if !demand.Includes(i) {
					d.deferCandidate(site, name)
					break
				}
				visit(Dependency{Path: name, Import: site})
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
			if _, admitted := d.scope.Files[name]; admitted || d.unavailable[name] {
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

// Inspect the directory without expanding it or triggering a manifest read.
// A stable representative makes this independent of catalog iteration order.
func (d *Dependencies) deferGoPackage(site ir.ImportID, dir string) {
	var first string
	for _, name := range d.directory(dir) {
		if goSource(name, false) && (first == "" || name < first) {
			first = name
		}
	}
	if first != "" {
		d.deferCandidate(site, first)
	}
}

func goSource(name string, tests bool) bool {
	return (tests || !strings.HasSuffix(name, "_test.go")) && Detect(name) == "go"
}

// A package can have many importers and many files. Enumerate its directory
// once and only widen to test siblings for an explicit test root.
func (d *Dependencies) goPackage(dir string, tests bool, add func(string)) {
	if withTests, seen := d.packages[dir]; seen && (withTests || !tests) {
		return
	}
	d.packages[dir] = tests
	for _, name := range d.directory(dir) {
		if goSource(name, tests) {
			add(name)
		}
	}
}
