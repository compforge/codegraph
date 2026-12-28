package ir

import "github.com/compforge/codegraph/pkg"

// AnalysisPlan belongs to one compilation. Cached syntax and lexical
// bindings remain complete for future builds with different goals.
type AnalysisPlan struct {
	StructureOnly bool
	DemandDriven  bool
}

// +spec=Before name binding, only a proven local read or write in its own
// callable can be omitted. Keep selectors for subsequent demand planning.
// +why=An operand may still be needed for inference even when the reference
// itself has no independent consumer outside the document.
// +link=component://docs/compiler/README.md#分析目标与执行计划
func (p AnalysisPlan) OmitReference(f Facts, r Reference, target int, state MatchState) bool {
	if !p.DemandDriven || state != Bound || r.Member || r.Receiver != "" || r.BindingRoot != "" {
		return false
	}
	switch r.UseKind() {
	case NameUse, pkg.Reads, pkg.Writes, ReadWriteUse:
	default:
		return false
	}
	d := f.Declarations[target]
	return (d.Kind == "variable" || d.Kind == "constant") && d.Parent >= 0 && d.Parent == r.Owner && f.Declarations[d.Parent].IsCallable()
}

// +spec=Refine all candidates together when any target crosses a document.
// +link=component://docs/compiler/README.md#依赖发现与细化
func (p AnalysisPlan) DeferName(path string, u Use) bool {
	return p.DemandDriven && u.Form == NameUse && !u.crossesDocument(path)
}

// Keep the entire target set at a boundary site. Local declarations can
// share a call site with cross-document dispatch candidates.
func (p AnalysisPlan) Navigation(path string, u Use) bool {
	return !p.DemandDriven || u.IsHeritage() || u.Form == pkg.UsesResource || u.crossesDocument(path)
}
