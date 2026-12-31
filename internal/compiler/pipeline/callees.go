package pipeline

import (
	"context"
	"fmt"

	"github.com/compforge/codegraph/internal/compiler/analysis/module"
	"github.com/compforge/codegraph/internal/ir"
)

// CalleeImports computes discovery needs for a resolved declaration.
// It never rewrites imports or their ordinals in compiler input.
// +spec=Omit an import only with positive evidence that every binding is
// used exclusively outside the selected callable's local dependency group.
// +link=component://docs/scheduler.md#按声明查找直接调用
func CalleeImports(ctx context.Context, g *ir.Graph, caller ir.Ref) (ir.ImportDemand, error) {
	return module.ImportDemand(ctx, g.Index.Files[caller.Path], caller.Declaration)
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
