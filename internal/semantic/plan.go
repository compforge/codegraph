package semantic

import "github.com/compforge/codegraph/pkg"

// AnalysisPlan belongs to one compilation. Cached syntax and lexical
// bindings remain complete for future builds with different goals.
type AnalysisPlan struct {
	StructureOnly bool
	DemandDriven  bool
}

// +spec=Only an ordinary, proven local read or write in its own callable
// can be omitted. Receivers, call targets and captures remain available.
// +why=An operand may still be needed for inference even when the reference
// itself has no independent consumer outside the document.
// +link=component://docs/compiler.md#分析目标与执行计划
func (p AnalysisPlan) omitReference(f Facts, r Reference, target int, state MatchState) bool {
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

// SetControlFlow takes ownership of a freshly lowered CFG. Only this
// compilation's graph may be sliced, never the adapter's detached facts.
func (g *Graph) SetControlFlow(path string, flow ControlFlow) {
	if g.Plan.DemandDriven {
		flow.restrictToConsumers(g.Scope.Files[path])
	}
	g.Flow[path] = flow
}

// +spec=Keep every write, deletion and invalidation of a demanded name,
// even if it occurs after the read on a loop back edge.
// +why=VisibleBindings asks for imports and ambiguous bindings, exports
// read the module exit, callables read callee sites, and narrowing needs
// guarded receivers. Keep all scopes of a name when in doubt.
// +link=component://docs/compiler.md#分析目标与执行计划
func (flow *ControlFlow) restrictToConsumers(f Facts) {
	needed := make(map[string]bool)
	if table := f.Lexical; table != nil {
		for _, b := range table.Bindings {
			if b.Scope == 0 || b.Kind == "import" || len(table.names[b.Scope][b.Name]) > 1 {
				needed[b.Name] = true
			}
		}
	}
	for _, call := range f.Calls {
		needed[call.Name] = true
	}
	if len(flow.Operands) > 0 {
		receivers := make(map[Span]bool, len(f.MemberReceivers))
		for _, site := range f.MemberReceivers {
			receivers[site] = true
		}
		used := map[FlowVariable]bool{}
		for _, block := range flow.Blocks {
			for _, a := range block.Accesses {
				// A guarded value can reach a receiver through an alias or
				// a branch operand, before its binding is available to the plan.
				if a.Kind == LoadName && (receivers[a.Span] || f.Values != nil && f.Values.Values[a.Span].Op == ValueName) {
					used[a.Variable] = true
				}
			}
		}
		for _, block := range flow.Blocks {
			for i, edge := range block.Successors {
				if guard := edge.Guard; guard != nil {
					if used[guard.Variable] {
						needed[guard.Variable.Name] = true
					} else {
						block.Successors[i].Guard = nil
						delete(flow.Operands, guard.Class)
					}
				}
			}
		}
	}
	for i := range flow.Blocks {
		block := &flow.Blocks[i]
		accesses := block.Accesses[:0]
		for _, a := range block.Accesses {
			if needed[a.Variable.Name] {
				accesses = append(accesses, a)
			}
		}
		block.Accesses = accesses
		unknown := block.UnknownWrites[:0]
		for _, v := range block.UnknownWrites {
			if needed[v.Name] {
				unknown = append(unknown, v)
			}
		}
		block.UnknownWrites = unknown
	}
}

// +spec=Refine all candidates together when any target crosses a document.
// +link=component://docs/compiler.md#依赖发现与细化
func (p AnalysisPlan) DeferName(path string, u Use) bool {
	return p.DemandDriven && u.Form == NameUse && !u.crossesDocument(path)
}

// Keep the entire target set at a boundary site. Local declarations can
// share a call site with cross-document dispatch candidates.
func (p AnalysisPlan) navigation(path string, u Use) bool {
	return !p.DemandDriven || u.Form == pkg.UsesResource || u.crossesDocument(path)
}
