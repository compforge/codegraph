package pipeline

import (
	"context"
	"slices"

	"github.com/compforge/codegraph/internal/ir"
)

// CallerDemand starts at an explicitly exported top-level function.
// Methods, opaque exports and escaping values still need module reachability.
func CallerDemand(g *ir.Graph, subject ir.Ref) ir.CallerDemand {
	f := g.Files[subject.Path]
	d := f.Declarations[subject.Declaration]
	demand := ir.CallerDemand{Name: d.Name}
	if d.Kind != "function" || d.Parent >= 0 || len(f.ExportItems) == 0 || !f.HasStaticBindings() || f.NonCallUses()[d.Name] {
		return demand
	}
	for _, item := range f.ExportItems {
		if item.Local == d.Name && !item.TypeOnly && item.Name != "" {
			demand.Exports = append(demand.Exports, item.Name)
		}
	}
	return demand
}

// RequireCallback retains the dependencies that may invoke an imported
// function value. Module-wide searches already follow every import.
// +link=component://docs/scheduler.md#按导出名追踪
func RequireCallback(g *ir.Graph, target ir.CallerDemand, path string) bool {
	return len(target.Exports) > 0 && g.Require(path, ir.Demand{Kind: ir.DependencyClosure})
}

// CallerImports only drives eager forward discovery. The reverse index
// independently visits every import, including renamed re-export chains.
// +link=component://docs/scheduler.md#反向查找调用者
func CallerImports(ctx context.Context, g *ir.Graph, path string, target ir.CallerDemand) (ir.ImportDemand, error) {
	f := g.Files[path]
	demand := callerImports(f, g.Demand(path).Kind, target)
	return demand, traceCallerImports(ctx, f, target, demand)
}

func callerImports(f ir.Facts, kind ir.DemandKind, target ir.CallerDemand) ir.ImportDemand {
	if kind == ir.DependencyClosure {
		return f.DemandImports(ir.DependencyClosure)
	}
	if len(target.Exports) == 0 || len(f.Imports) == 0 || !f.HasStaticBindings() {
		return f.DemandImports(ir.AllExports)
	}
	demand := make(ir.ImportDemand, len(f.Imports))
	for i, imp := range f.Imports {
		if len(imp.Bindings) == 0 {
			demand[i].Kind = ir.AllExports
		}
		for _, b := range imp.Bindings {
			if b.Form != ir.FormNamed || b.Name == "" || b.Local == target.Name || slices.Contains(target.Exports, b.Name) {
				demand[i].Kind = ir.AllExports
				break
			}
		}
	}
	return demand
}
