package ir

import (
	"iter"

	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/graph"
)

const (
	AmbiguousTarget graph.GapKind = "ambiguous_target"
	MissingModule   graph.GapKind = "missing_module"
	MissingBinding  graph.GapKind = "missing_binding"
	MissingRole     graph.GapKind = "missing_role"
	MissingTarget   graph.GapKind = "missing_target"
	MissingEvidence graph.GapKind = "missing_evidence"
	UncheckedTarget graph.GapKind = "unchecked_target"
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
	row.Failures[item.Site.Binding] = importFailure{Name: item.ImportedName, Span: span, Reason: reason}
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
	// Retained source items have a site but no solve-local decision yet.
	if r == nil {
		return UncheckedModule
	}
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
	if n.NodeKind == pkg.TypeAlias && n.Alias != nil {
		return n.Alias.gaps(ctx)
	}
	b := n.Binding
	if n.NodeKind != pkg.Import && (n.NodeKind != pkg.Export || b == nil || b.Site.Import < 0) {
		return nil
	}
	return func(yield func(graph.Gap) bool) {
		if b == nil || b.Site.Import < 0 || n.Location == nil {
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
	if e.RelationKind != pkg.Imports && e.RelationKind != pkg.Aliases {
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

func (p AnalysisPlan) gapContext() graph.GapContext {
	switch {
	case p.StructureOnly:
		return graph.GapContext{Through: graph.O0}
	case p.DemandDriven:
		return graph.GapContext{Through: graph.O1}
	default:
		return graph.GapContext{Through: graph.O2}
	}
}

// All language linkers have finished. Evaluate bindings before dropping
// compiler inputs or writing a checkpoint.
// +link=component://docs/ir/README.md#导入完整性
func (g *Graph) refreshBindings() {
	ctx := g.Plan.gapContext()
	x := g.Index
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
		if e.RelationKind == pkg.Imports || e.RelationKind == pkg.Aliases {
			e.Level = graph.EvaluateLevel(e, ctx)
		}
	}
}
