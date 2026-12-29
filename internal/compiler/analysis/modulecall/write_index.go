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

type writeFacts struct {
	writes       map[mutation]ir.SourceLocation
	lastWrite    map[mutation]ir.SourceLocation
	local        map[mutation]bool
	classChanges map[ir.SourceLocation]bool
	prior        map[ir.SourceLocation]ir.DefinitionSet
}

// WriteIndex derives the write history for one fixed set of calls and arguments.
// Each stage supplies its own bindings before the first Analyze. Borrow the
// resulting resolver only until Release.
// +link=component://docs/resource.md#计算与释放契约
type WriteIndex struct {
	graph  *ir.Graph
	paths  []string
	calls  map[ir.SourceLocation]ir.Ref
	inputs map[ir.SourceLocation][]ir.ArgumentBinding
	facts  *writeFacts
}

func NewWriteIndex(g *ir.Graph, paths []string) *WriteIndex {
	return &WriteIndex{graph: g, paths: paths, inputs: g.Resolution.ParameterInputs}
}

func (w *WriteIndex) Analyze(ctx context.Context) error {
	if err := ctx.Err(); err != nil || w.facts != nil {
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
	facts := r.writeFacts
	w.facts = &facts
	return nil
}

// +spec=Borrow the completed write tables for this execution only. Neither
// the resolver nor its callback solver may retain a previous request's context.
// +link=component://docs/resource.md#计算与释放契约
func (w *WriteIndex) Resolver(ctx context.Context) *Resolver {
	r := NewResolver(ctx, w.graph)
	r.calls, r.inputs, r.writeFacts = w.calls, w.inputs, *w.facts
	return r
}

func (w *WriteIndex) Release() {
	w.facts = nil
}
