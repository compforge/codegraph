package modulecall

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg/resource"
)

var (
	_ resource.Analyzer = (*WriteIndex)(nil)
	_ resource.Resource = (*WriteIndex)(nil)
)

// WriteIndex derives the write history for one fixed set of calls and arguments.
// Each stage supplies its own bindings before the first Analyze. Borrow the
// resulting resolver only until Release.
// +link=component://docs/resource.md#计算与释放契约
type WriteIndex struct {
	graph    *ir.Graph
	paths    []string
	calls    map[ir.SourceLocation]ir.Ref
	inputs   map[ir.SourceLocation][]ir.ArgumentBinding
	Resolver *Resolver
}

func NewWriteIndex(g *ir.Graph, paths []string) *WriteIndex {
	return &WriteIndex{graph: g, paths: paths, inputs: g.Resolution.ParameterInputs}
}

func (w *WriteIndex) Analyze(ctx context.Context) error {
	if err := ctx.Err(); err != nil || w.Resolver != nil {
		return err
	}
	r := NewResolver(ctx, w.graph)
	r.calls, r.inputs = w.calls, w.inputs
	if err := r.indexWrites(w.paths); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	w.Resolver = r
	return nil
}

func (w *WriteIndex) Release() {
	w.Resolver = nil
}
