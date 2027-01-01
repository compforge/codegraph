package ir

import (
	"iter"

	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/graph"
)

const (
	AmbiguousTarget graph.GapKind = "ambiguous_target"
	DeferredModule  graph.GapKind = "deferred_module"
	MissingModule   graph.GapKind = "missing_module"
	MissingBinding  graph.GapKind = "missing_binding"
	MissingRole     graph.GapKind = "missing_role"
	MissingTarget   graph.GapKind = "missing_target"
	MissingEvidence graph.GapKind = "missing_evidence"
	UncheckedTarget graph.GapKind = "unchecked_target"
	UncheckedModule graph.GapKind = "unchecked_module"
)

// ModuleResolution belongs to the statement, including re-exports. Each
// binding borrows the same record for the lifetime of this compilation.
type ModuleResolution struct {
	Status    ModuleStatus
	Reference string
	Span      Span
	Failures  map[int]importFailure
	match     *ModuleMatch // Borrowed until FinishPreparation. Never checkpointed.
}

type importFailure struct {
	Name, Reason string
	Span         Span
}

// ModuleResolution returns the same statement record as its import and
// re-export nodes. Use the original import ordinal, even for filtered work.
func (x *Result) ModuleResolution(path string, ordinal int) *ModuleResolution {
	return &x.imports[path][ordinal]
}

func (r *ModuleResolution) deferredImport() string {
	if r != nil && r.Status == ModuleDeferred {
		return r.Reference
	}
	return ""
}

// Match borrows the immutable document and gitlink targets during preparation.
func (r *ModuleResolution) Match() ModuleMatch {
	if r.match == nil {
		return ModuleMatch{}
	}
	return *r.match
}

// +spec=Publish the module decision with its targets before linking exports.
// Name binding can add failures without changing that decision.
// +link=component://docs/ir/README.md#导入完整性
func (x *Graph) ResolveModule(f Facts, ordinal int, match ModuleMatch) {
	row := x.resolveModule(f, ordinal, len(match.Documents)+len(match.Gitlinks))
	if row.Status == ModuleResolved {
		row.match = &match
	}
}

// ResolvePackage records the same decision for package roots. The package
// linker emits their edges directly without a document matching pass.
func (x *Graph) ResolvePackage(f Facts, ordinal, targets int) ModuleStatus {
	return x.resolveModule(f, ordinal, targets).Status
}

func (x *Graph) resolveModule(f Facts, ordinal, targets int) *ModuleResolution {
	row := x.ModuleResolution(f.Path, ordinal)
	row.Status = x.Scope.Resolution.ModuleStatus(f, ordinal, targets)
	row.match, row.Failures = nil, nil
	return row
}

// ImportFailure belongs to the selected name, independent of its uses.
func (n Node) ImportFailure() string {
	b := n.Binding
	if b == nil || b.module == nil {
		return ""
	}
	return b.module.Failures[b.Site.Binding].Reason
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
func (r *ModuleResolution) gap() graph.GapKind {
	// Retained source items have a site but no solve-local decision yet.
	if r == nil {
		return UncheckedModule
	}
	switch r.Status {
	case ModuleUnknown:
		return UncheckedModule
	case ModuleDeferred:
		return DeferredModule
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
	if n.NodeKind != pkg.Import && n.NodeKind != pkg.Export {
		return nil
	}
	return func(yield func(graph.Gap) bool) {
		if b == nil || n.Location == nil || n.NodeKind == pkg.Import && b.IsLocalExport() {
			yield(graph.Gap{Kind: MissingEvidence, Required: graph.O0})
			return
		}
		if ctx.Through == graph.O0 {
			return
		}
		// A local export only promises an immediate name binding. Any
		// missing module belongs to the import it aliases.
		// +link=component://docs/ir/README.md#导出完整性
		if b.IsLocalExport() {
			switch b.LocalState {
			case NotApplicable:
				yield(graph.Gap{Kind: UncheckedTarget, Required: graph.O1})
			case Unresolved:
				kind := MissingBinding
				if b.Form == FormDefault && b.LocalName == "" {
					// An opaque expression has no local name to look up.
					kind = MissingTarget
				}
				yield(graph.Gap{Kind: kind, Required: graph.O1})
			}
			return
		}
		if kind := b.module.gap(); kind != "" {
			yield(graph.Gap{Kind: kind, Required: graph.O1})
			return
		}
		if b.module.Status == ModuleResolved && n.ImportFailure() != "" {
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
		if !e.Confidence.Valid() || len(e.Evidence) == 0 {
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
	for _, items := range g.ModuleItems {
		for i := range items {
			item := &items[i]
			n := g.Nodes[item.Ref]
			n.Level = graph.EvaluateLevel(n, ctx)
			// Only the solve's copy can hold temporary targets. O0 can
			// still be sharing an untouched local export with the source.
			if n.Binding != item.ModuleBinding {
				n.Binding.bound = nil
				n.Binding.localTargets = nil
			}
			g.Nodes[item.Ref] = n
		}
	}
	for i := range g.Edges {
		e := &g.Edges[i]
		if e.RelationKind == pkg.Imports || e.RelationKind == pkg.Aliases {
			e.Level = graph.EvaluateLevel(e, ctx)
		}
	}
}
