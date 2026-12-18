package flow

import "github.com/compforge/codegraph/internal/ir"

// Record takes ownership of a freshly lowered CFG. Only this
// compilation's graph may be sliced, never the adapter's detached facts.
func Record(g *ir.Graph, path string, flow ir.ControlFlow) {
	if g.Plan.DemandDriven {
		restrictToConsumers(&flow, g.Scope.Files[path])
	}
	g.Flow[path] = flow
}

// +spec=Keep every write, deletion and invalidation of a demanded name,
// even if it occurs after the read on a loop back edge.
// +why=VisibleBindings asks for imports and ambiguous bindings, exports
// read the module exit, callables read callee and callback sites, and narrowing needs
// guarded receivers. Keep all scopes of a name when in doubt.
// +link=component://docs/compiler.md#分析目标与执行计划
func restrictToConsumers(flow *ir.ControlFlow, f ir.Facts) {
	needed := make(map[string]bool)
	if table := f.Lexical; table != nil {
		for _, b := range table.Bindings {
			if b.Scope == 0 || b.Kind == "import" || table.HasMultipleBindings(b.Scope, b.Name) {
				needed[b.Name] = true
			}
		}
	}
	for _, call := range f.Calls {
		needed[call.Name] = true
	}
	if f.Values != nil {
		for _, site := range f.Values.CallbackNames {
			needed[f.Values.Values[site].Name] = true
		}
	}
	if flow.HasGuards() {
		receivers := make(map[ir.Span]bool, len(f.MemberReceivers))
		for _, site := range f.MemberReceivers {
			receivers[site] = true
		}
		used := map[ir.FlowVariable]bool{}
		for _, block := range flow.Blocks {
			for _, a := range block.Accesses {
				// A guarded value can reach a receiver through an alias or
				// a branch operand, before its binding is available to the plan.
				if a.Kind == ir.LoadName && (receivers[a.Span] || f.Values != nil && f.Values.Values[a.Span].Op == ir.ValueName) {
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
						delete(flow.Operands, guard.Operand)
					}
				}
			}
		}
	}
	if f.Values != nil {
		retainCopySources(flow, f.Values, needed)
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

// +spec=A demanded copy needs its source at the write, transitively.
// Preserve all writes to each such name before slicing the flow graph.
// +link=component://docs/analysis.md#方法值与调用签名
func retainCopySources(flow *ir.ControlFlow, values *ir.ValueFlow, needed map[string]bool) {
	writes := map[string][]ir.Span{}
	var pending []ir.Span
	for _, block := range flow.Blocks {
		for _, a := range block.Accesses {
			if a.Kind != ir.StoreName {
				continue
			}
			at := values.CopySource(a.Span)
			if needed[a.Variable.Name] {
				pending = append(pending, at)
			} else {
				writes[a.Variable.Name] = append(writes[a.Variable.Name], at)
			}
		}
	}
	seen := map[ir.Span]bool{}
	for len(pending) > 0 {
		last := len(pending) - 1
		at := pending[last]
		pending = pending[:last]
		if seen[at] {
			continue
		}
		seen[at] = true
		expr := values.Values[at]
		switch expr.Op {
		case ir.AliasValue:
			pending = append(pending, expr.Input)
		case ir.ChoiceValue:
			pending = append(pending, expr.Input, expr.Alternative)
		case ir.ValueName:
			if !needed[expr.Name] {
				needed[expr.Name] = true
				pending = append(pending, writes[expr.Name]...)
			}
		}
	}
}
