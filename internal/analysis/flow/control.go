package flow

import "github.com/compforge/codegraph/internal/ir"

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
	// Every alias, return and argument refers to the operand at its
	// original load. Retain writes only for variables used by such reads.
	if v := f.Values; flow.HasGuards() || v != nil {
		// Dispatch follows local copies to their parameter entry definitions.
		parameters := map[ir.Span]bool{}
		if v != nil {
			for _, slots := range v.ParameterSites {
				for _, site := range slots {
					if site.End != 0 {
						parameters[site] = true
					}
				}
			}
		}
		receivers := make(map[ir.Span]bool, len(f.MemberReceivers))
		for _, site := range f.MemberReceivers {
			receivers[site] = true
		}
		used := map[ir.FlowVariable]bool{}
		// A tested alias consumes the original guard even if the
		// boolean itself is never a member receiver.
		if v != nil {
			for store, guard := range v.ConditionAliases {
				used[store.Variable] = true
				needed[guard.Variable.Name] = true
			}
		}
		for _, block := range flow.Blocks {
			for _, a := range block.Accesses {
				// A guarded value can reach a receiver through an alias or
				// a branch operand, before its binding is available to the plan.
				if a.Kind == ir.LoadName && (receivers[a.Span] || v != nil && v.Values[a.Span].Op == ir.ValueName) {
					used[a.Variable] = true
				}
			}
		}
		for _, block := range flow.Blocks {
			if v != nil {
				for _, a := range block.Accesses {
					source := parameters[a.Span] || v.WriteSources[a.Span].End != 0 || v.Values[a.Span].Op == ir.AliasValue
					if used[a.Variable] && (a.Kind == ir.StoreMember || a.Kind == ir.StoreName && source) {
						needed[a.Variable.Name] = true
					}
				}
			}
			for i, edge := range block.Successors {
				if guard := edge.Guard; guard != nil {
					// A predicate call selects its tested slot only after imports
					// and callables bind. Keep writes to every possible argument.
					if guard.Kind == ir.TypeTest {
						for _, arg := range v.Arguments[guard.Operand] {
							if value := v.Values[arg]; value.Op == ir.ValueName {
								needed[value.Name] = true
							}
						}
						continue
					}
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
