package pipeline

import (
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

// CallerImports only drives eager forward discovery. The reverse index
// independently visits every import, including renamed re-export chains.
// +link=component://docs/scheduler.md#反向查找调用者
func CallerImports(f ir.Facts, target ir.CallerDemand) ir.ImportDemand {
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
