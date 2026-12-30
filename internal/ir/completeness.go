package ir

import (
	"iter"

	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/graph"
)

const (
	MissingModule   graph.GapKind = "missing_module"
	MissingBinding  graph.GapKind = "missing_binding"
	MissingTarget   graph.GapKind = "missing_target"
	MissingEvidence graph.GapKind = "missing_evidence"
	UncheckedModule graph.GapKind = "unchecked_module"
)

// moduleResolution belongs to the statement, including re-exports. Each
// binding borrows the same record for the lifetime of this compilation.
type moduleResolution struct {
	Status    ModuleStatus
	Reference string
	Span      Span
	Failures  map[int]importFailure
}

type importFailure struct {
	Name, Reason string
	Span         Span
}

func (x *Index) ResolveModule(f Facts, ordinal, targets int) ModuleStatus {
	status := x.Resolution.ModuleStatus(f, ordinal, targets)
	row := &x.imports[f.Path][ordinal]
	row.Status, row.Failures = status, nil
	return status
}

func (x *Index) RecordImportFailure(path string, item ModuleItem, span Span, reason string) {
	row := &x.imports[path][item.Site.Import]
	if row.Failures == nil {
		row.Failures = make(map[int]importFailure)
	}
	row.Failures[item.Site.Binding] = importFailure{Name: item.Binding.ImportedName, Span: span, Reason: reason}
}

// ModuleStatus is independent of the name selected from that module.
func (b ModuleBinding) ModuleStatus() ModuleStatus {
	if b.module == nil {
		return ModuleUnknown
	}
	return b.module.Status
}

// +spec=An unknown module has not been checked. A missing static target
// may benefit from discovery. External and dynamic boundaries end lookup.
// +link=component://docs/ir/README.md#导入完整性
func (r *moduleResolution) gap() graph.GapKind {
	switch r.Status {
	case ModuleUnknown:
		return UncheckedModule
	case ModuleMissing:
		return MissingModule
	}
	return ""
}

var (
	_ graph.Element = Node{}
	_ graph.Element = Edge{}
)

func (n Node) Gaps(ctx graph.GapContext) iter.Seq[graph.Gap] {
	b := n.Binding
	if n.NodeKind != pkg.Import && (n.NodeKind != pkg.Export || b == nil || b.Site.Import < 0) {
		return nil
	}
	return func(yield func(graph.Gap) bool) {
		if b == nil || b.module == nil || n.Location == nil {
			yield(graph.Gap{Kind: MissingEvidence, Required: graph.O0})
			return
		}
		if ctx.Through == graph.O0 {
			return
		}
		if kind := b.module.gap(); kind != "" {
			yield(graph.Gap{Kind: kind, Required: graph.O1})
			return
		}
		if _, failed := b.module.Failures[b.Site.Binding]; failed && b.module.Status == ModuleResolved {
			yield(graph.Gap{Kind: MissingBinding, Required: graph.O1})
		}
	}
}

func (e Edge) Gaps(ctx graph.GapContext) iter.Seq[graph.Gap] {
	if e.RelationKind != pkg.Imports {
		return nil
	}
	return func(yield func(graph.Gap) bool) {
		if ctx.Through == graph.O0 {
			return
		}
		if e.Source == (Ref{}) || e.Target == (Ref{}) {
			if !yield(graph.Gap{Kind: MissingTarget, Required: graph.O1}) {
				return
			}
		}
		if !e.Confidence.Valid() || len(e.Evidence) == 0 && e.Basis == "" {
			yield(graph.Gap{Kind: MissingEvidence, Required: graph.O1})
		}
	}
}

// All language linkers have finished. Evaluate only the elements covered
// by import rules before dropping compiler inputs or writing a checkpoint.
// +link=component://docs/ir/README.md#导入完整性
func (g *Graph) refreshImports() {
	ctx := graph.GapContext{Through: graph.O2}
	switch {
	case g.Plan.StructureOnly:
		ctx.Through = graph.O0
	case g.Plan.DemandDriven:
		ctx.Through = graph.O1
	}
	x := g.Index
	if len(x.imports) == 0 {
		return
	}
	for _, items := range x.ModuleItems {
		for i := range items {
			item := &items[i]
			if item.Site.Import < 0 {
				continue
			}
			n := x.Nodes[item.Ref]
			n.Level = graph.EvaluateLevel(n, ctx)
			x.Nodes[item.Ref] = n
		}
	}
	for i := range x.Edges {
		e := &x.Edges[i]
		if e.RelationKind == pkg.Imports {
			e.Level = graph.EvaluateLevel(e, ctx)
		}
	}
}
