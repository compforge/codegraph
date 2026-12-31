package pipeline

import (
	"context"
	"fmt"

	"github.com/compforge/codegraph/internal/compiler/analysis/module"
	"github.com/compforge/codegraph/internal/ir"
)

// CalleeImports identifies the caller and its discovery needs in one immutable extraction.
// It never rewrites imports or their ordinals in compiler input.
// +spec=Omit an import only with positive evidence that every binding is
// used exclusively outside the selected callable's local dependency group.
// +link=component://docs/scheduler.md#按声明查找直接调用
func CalleeImports(ctx context.Context, f ir.Facts, offset int) (ir.Ref, ir.ImportDemand, error) {
	target, err := CallableAt(f, offset)
	if err != nil {
		return ir.Ref{}, nil, err
	}
	demand, err := module.ImportDemand(ctx, f, target)
	return ir.DeclarationRef(f.Path, target), demand, err
}

// CallableAt locates a unique declaration before choosing a search direction.
func CallableAt(f ir.Facts, offset int) (int, error) {
	target := -1
	for i, d := range f.Declarations {
		if !d.IsCallable() || offset < d.NameSpan.Start || offset >= d.NameSpan.End {
			continue
		}
		if target >= 0 {
			return -1, fmt.Errorf("ambiguous callable at %s byte %d", f.Path, offset)
		}
		target = i
	}
	if target < 0 {
		return -1, fmt.Errorf("no callable declaration name at %s byte %d", f.Path, offset)
	}
	return target, nil
}
