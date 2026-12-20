package module

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
)

func (r Rules) callables(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	resolver := callableResolver{ctx: ctx, graph: g, cache: make(map[ir.SourceLocation]ir.CallableBinding)}
	bind := func(at ir.SourceLocation, basis string, blocked bool) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		binding := ir.CallableBinding{Targets: functions(g, g.Names[at]), Basis: basis}
		if len(binding.Targets) == 0 {
			copies, err := resolver.copies(at, blocked)
			if err != nil {
				return err
			}
			binding = copies
			binding.Basis = "callable_binding"
		}
		return g.BindCallable(at, binding, limit)
	}
	for _, path := range paths {
		// A result can be used in a closure even when the call has no
		// publishable owner. The calls pass enforces publication eligibility.
		for _, call := range g.Scope.Files[path].Calls {
			at := ir.SourceLocation{Path: path, Span: call.CalleeSpan()}
			// +spec=The last name in (options.run ?? fallback)() represents
			// only one alternative. Resolve the complete operand as a value.
			// +link=component://docs/analysis.md#方法值与调用签名
			if call.CalleeExpression.End != 0 {
				binding, err := resolver.operand(at)
				if err != nil {
					return err
				}
				binding.Basis = "callable_binding"
				if err := g.BindCallable(at, binding, limit); err != nil {
					return err
				}
				continue
			}
			basis := "lexical_binding"
			if ref := g.CalleeAt(path, call.NameSpan); ref != nil && (ref.Basis == "imported_binding" || ref.Basis == "lexical_binding") {
				basis = ref.Basis
			} else if call.Imported {
				basis = "imported_binding"
			}
			if err := bind(at, basis, call.Blocked); err != nil {
				return err
			}
		}
		// A callback argument can supply a return type without being a call
		// in the source. Never add these operands to the published call sites.
		if flow := g.Scope.Files[path].Values; flow != nil {
			for _, site := range flow.CallbackNames {
				if err := bind(ir.SourceLocation{Path: path, Span: site}, "callable_binding", false); err != nil {
					return err
				}
			}
		}
	}
	return ctx.Err()
}

func functions(g *ir.Graph, b ir.NameBinding) []bindingTarget {
	var targets []bindingTarget
	for _, t := range b.Targets {
		if !t.IsDeclaration() {
			continue
		}
		d := g.Scope.Files[t.Path].Declarations[t.Declaration]
		if d.Kind == "function" || d.Callable {
			targets = append(targets, t)
		}
	}
	return targets
}

type callableResolver struct {
	ctx   context.Context
	graph *ir.Graph
	cache map[ir.SourceLocation]ir.CallableBinding
	// Only the calls pass can follow a member to its converged value.
	selections map[ir.SourceLocation]ir.Selection
}

// A copy reads its source at the assignment, before later writes. Only
// reaching definitions can authorize following mutable initializers.
func (r *callableResolver) copies(at ir.SourceLocation, blocked bool) (ir.CallableBinding, error) {
	g := r.graph
	if !blocked {
		if sources := g.ValueSources(at); len(sources) > 0 {
			return r.join(at.Path, sources)
		}
	}
	// A lexical alias can be outside this CFG, for example an exported
	// constant. Mutable writes have no such fallback through the declaration.
	site := g.Names[at].ValueSite
	if flow := g.Scope.Files[site.Path].Values; flow != nil && flow.Values[site.Span].InitializerOnly {
		return ir.CallableBinding{}, nil
	}
	return r.operand(site)
}

// +spec=A flow join needs evidence from every alternative. Deduplicate
// declarations and expression sites separately until receivers are known.
// +link=component://docs/analysis.md#方法值与调用签名
func (r *callableResolver) join(path string, sites []ir.Span) (ir.CallableBinding, error) {
	if len(sites) == 1 {
		return r.operand(ir.SourceLocation{Path: path, Span: sites[0]})
	}
	var out ir.CallableBinding
	seen := map[ir.SourceLocation]bool{}
	for _, site := range sites {
		b, err := r.operand(ir.SourceLocation{Path: path, Span: site})
		if err != nil || b.SourceCount() == 0 {
			return ir.CallableBinding{}, err
		}
		if err := r.graph.ChargeFlow(b.SourceCount()); err != nil {
			return ir.CallableBinding{}, err
		}
		out.Targets = append(out.Targets, b.Targets...)
		for _, source := range b.Operands {
			if !seen[source] {
				seen[source] = true
				out.Operands = append(out.Operands, source)
			}
		}
	}
	out.Targets = uniqueBindingTargets(out.Targets)
	return out, nil
}

func (r *callableResolver) operand(at ir.SourceLocation) (ir.CallableBinding, error) {
	if at.End <= at.Start {
		return ir.CallableBinding{}, nil
	}
	if err := r.ctx.Err(); err != nil {
		return ir.CallableBinding{}, err
	}
	if b, ok := r.cache[at]; ok {
		return b, nil
	}
	flow := r.graph.Scope.Files[at.Path].Values
	if flow == nil {
		return ir.CallableBinding{}, nil
	}
	if err := r.graph.ChargeFlow(1); err != nil {
		return ir.CallableBinding{}, err
	}
	// An unfinished entry cuts recursive copies. A cycle cannot prove
	// the complete set, even when another branch has a named target.
	r.cache[at] = ir.CallableBinding{}
	expr := flow.Values[at.Span]
	var b ir.CallableBinding
	var err error
	switch expr.Op {
	case ir.FunctionType:
		if i, ok := flow.FunctionLiterals[at.Span]; ok {
			b.Targets = []bindingTarget{{Ref: ir.DeclarationRef(at.Path, i), Confidence: ir.Constrained}}
		}
	case ir.AliasValue:
		if !expr.Nullable {
			b, err = r.operand(ir.SourceLocation{Path: at.Path, Span: expr.Input})
		}
	case ir.ChoiceValue:
		b, err = r.join(at.Path, []ir.Span{expr.Input, expr.Alternative})
	case ir.ValueName, ir.MemberValue:
		name, known := r.graph.Names[at]
		if !known && expr.Op == ir.MemberValue && expr.Selector.End != 0 {
			if r.selections == nil {
				b.Operands = []ir.SourceLocation{at}
			} else {
				key := ir.SourceLocation{Path: at.Path, Span: expr.Selector}
				b.Targets, err = r.memberTargets(r.selections[key])
			}
		} else if len(name.Targets) <= 1 {
			b.Targets = functions(r.graph, name)
			if len(b.Targets) == 0 {
				b, err = r.copies(at, false)
			} else {
				b.Targets[0].Confidence = b.Targets[0].Confidence.Weaker(ir.Constrained)
			}
		}
	}
	r.cache[at] = b
	return b, err
}
