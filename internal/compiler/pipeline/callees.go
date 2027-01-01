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

// CalleeDemand derives import requirements from the source graph and
// retains package-local decisions until the next sibling is admitted.
type CalleeDemand struct {
	root           string
	packageImports map[string]ir.ImportDemand
	resolvePackage extension.PackageImports
}

func NewCalleeDemand(roots []string, resolve extension.PackageImports) *CalleeDemand {
	d := &CalleeDemand{root: roots[0]}
	if len(roots) == 1 {
		d.resolvePackage = resolve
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
		next, known := demands[p]
		for i := range previous {
			if !previous.Includes(i) && (!known || next.Includes(i)) {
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
	f := g.Files[path]
	demand := g.Demand(path)
	if demand.Kind == ir.NoDemand {
		if imports, ok := d.packageImports[path]; ok {
			return imports, nil
		}
		if path == d.root {
			return module.ImportDemand(ctx, f, caller.Declaration)
		}
		// Language prerequisites such as package initializers have no import site.
		demand.Kind = ir.AllExports
	}
	return module.ForwardImports(ctx, f, demand)
}

// FollowImport propagates closure in both directions of call analysis.
// Ordinary caller candidates use the reverse index for reachability.
// +spec=A cycle can use a different declaration in the entry document.
// Widen to at least AllExports without losing a transitive closure.
// +link=component://docs/scheduler.md#按声明查找直接调用
func FollowImport(g *ir.Graph, callees *CalleeDemand, site ir.ImportID, path string, imports ir.ImportDemand) bool {
	demand := imports[site.Ordinal]
	if callees == nil {
		return demand.Kind == ir.DependencyClosure && g.Require(path, demand)
	}
	if path == callees.root || site.Path == path {
		demand.Merge(ir.Demand{Kind: ir.AllExports})
	}
	return g.Require(path, demand)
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
