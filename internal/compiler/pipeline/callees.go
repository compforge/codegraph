package pipeline

import (
	"context"
	"fmt"
	"path"
	"slices"

	"github.com/compforge/codegraph/internal/compiler/analysis/module"
	"github.com/compforge/codegraph/internal/extension"
	"github.com/compforge/codegraph/internal/ir"
)

// CalleeDemand is the forward reachability state of one call query.
// The graph owns source facts. Export demand and package import decisions
// belong to this request. A nil export set means all exports.
type CalleeDemand struct {
	exports        map[string]map[string]bool
	root           string
	packageImports map[string]ir.ImportDemand
	resolvePackage extension.PackageImports
}

func NewCalleeDemand(roots []string, resolve extension.PackageImports) *CalleeDemand {
	d := &CalleeDemand{exports: make(map[string]map[string]bool), root: roots[0]}
	if len(roots) == 1 {
		d.resolvePackage = resolve
	}
	for _, p := range roots[1:] {
		d.exports[p] = nil
	}
	return d
}

// Revisit rechecks earlier imports when a sibling completes a reference
// chain. Additional roots require the full dependency closure.
// +link=component://docs/scheduler.md#按声明查找直接调用
func (d *CalleeDemand) Revisit(ctx context.Context, g *ir.Graph, caller ir.Ref, paths []string) ([]string, error) {
	root := g.Files[caller.Path].Namespace
	if d.resolvePackage == nil || root == nil {
		return paths, nil
	}
	samePackage := func(p string) bool {
		ns := g.Files[p].Namespace
		return ns != nil && ns.Root == root.Root
	}
	if !slices.ContainsFunc(paths, samePackage) {
		return paths, nil
	}
	var files []ir.Facts
	for p := range g.Scope.DocumentsIn(path.Dir(caller.Path)) {
		if samePackage(p) {
			files = append(files, g.Files[p])
		}
	}
	demands, err := d.resolvePackage(ctx, files, caller)
	if err != nil {
		return nil, err
	}
	var retry []string
	for p, previous := range d.packageImports {
		for i, imp := range previous {
			if !imp.Required && demands[p].Includes(i) {
				retry = append(retry, p)
				break
			}
		}
	}
	d.packageImports = demands
	if len(retry) == 0 {
		return paths, nil
	}
	retry = append(retry, paths...)
	slices.Sort(retry)
	return slices.Compact(retry), nil
}

func (d *CalleeDemand) Imports(ctx context.Context, g *ir.Graph, caller ir.Ref, path string) (ir.ImportDemand, error) {
	if demand, ok := d.packageImports[path]; ok {
		return demand, nil
	}
	f := g.Files[path]
	names, reached := d.exports[path]
	if path == d.root && !reached {
		return module.ImportDemand(ctx, f, caller.Declaration)
	}
	return module.ForwardImports(ctx, f, names)
}

// Follow joins evidence from every incoming path. A back edge into the
// original file may consume a different declaration than the selected one.
// +spec=Reopen a reached document only for new names or a widening to all.
// +link=component://docs/scheduler.md#按声明查找直接调用
func (d *CalleeDemand) Follow(site ir.ImportID, path string, imports ir.ImportDemand) bool {
	reached, known := d.exports[path]
	if known && reached == nil {
		return false
	}
	if path == d.root || site.Path == path || imports == nil || len(imports[site.Ordinal].Names) == 0 {
		d.exports[path] = nil
		return known || path == d.root
	}
	if !known {
		reached = map[string]bool{}
		d.exports[path] = reached
	}
	before := len(reached)
	for _, name := range imports[site.Ordinal].Names {
		reached[name] = true
	}
	return known && before != len(reached)
}

// CallableAt locates a unique declaration before choosing a search direction.
func CallableAt(f ir.Facts, offset int) (ir.Ref, error) {
	target := -1
	for i, d := range f.Declarations {
		if !d.IsCallable() || offset < d.NameSpan.Start || offset >= d.NameSpan.End {
			continue
		}
		if target >= 0 {
			return ir.Ref{}, fmt.Errorf("ambiguous callable at %s byte %d", f.Path, offset)
		}
		target = i
	}
	if target < 0 {
		return ir.Ref{}, fmt.Errorf("no callable declaration name at %s byte %d", f.Path, offset)
	}
	return ir.DeclarationRef(f.Path, target), nil
}
