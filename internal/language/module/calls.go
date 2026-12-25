package module

import (
	"context"

	"github.com/compforge/codegraph/internal/analysis/binding"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

func (r Rules) Calls(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	return binding.ResolveCalls(ctx, g, paths, limit, r.DirectCalls(ctx, g))
}

func (r Rules) DirectCalls(ctx context.Context, g *ir.Graph) binding.CallRules {
	ns := &NamespaceIndex{g.Index, r.Policy}
	resolver := newCallableResolver(ctx, g)
	return binding.CallRules{
		Lookup: resolver.lookup,
		Hints: func(q ir.CallOperand, hints *binding.CallHints) error {
			return receiverHints(ctx, g, ns, q, hints)
		},
		Callable: resolver.callable,
		Unbound: func(q ir.CallOperand) ir.UnboundCallee {
			if q.Imported {
				return ir.UnknownCallee
			}
			if q.Blocked || q.Receiver != "" {
				return ir.DynamicCallee
			}
			// A shadowing local may still hold a proven callable.
			_, state := g.Scope.Files[q.Path].Local(ir.Reference{Name: q.Name, Span: q.CalleeSpan(), Kind: ir.CallTargetUse})
			if state == ir.Shadowed {
				return ir.DynamicCallee
			}
			return ir.UnknownCallee
		},
	}
}

// A known selection excludes unrelated callables. Inspect stored values
// only when the operation cannot use a selected method directly.
func (r *callableResolver) lookup(q ir.CallOperand) (ir.DirectCall, error) {
	if selected := r.graph.MemberCallee(q.Path, *q.Call); selected.Known {
		call := ir.DirectCall{Lookup: ir.SelectedMember, Methods: selectUse(r.graph.Scope.Files, selected, pkg.Calls).Members}
		if len(call.Methods) == 0 {
			targets, err := r.memberTargets(selected)
			if err != nil {
				return ir.DirectCall{}, err
			}
			call.Stored = ir.CallableBinding{Targets: targets, Basis: "callable_binding"}
		}
		return call, nil
	}
	if q.Blocked {
		return ir.DirectCall{Lookup: ir.HintsOnly}, nil
	}
	return ir.DirectCall{Lookup: ir.CallableFallback}, nil
}

// +spec=Every union alternative must identify a callable.
// +link=component://docs/analysis.md#属性中的函数值
func (r *callableResolver) memberTargets(s ir.Selection) ([]bindingTarget, error) {
	if len(s.Parts) > 0 {
		var targets []bindingTarget
		for _, part := range s.Parts {
			if !part.HasResult() && s.PartsKind() == ir.Intersection {
				continue
			}
			next, err := r.memberTargets(part)
			if err != nil || len(next) == 0 {
				return nil, err
			}
			if err := r.graph.ChargeFlow(len(next)); err != nil {
				return nil, err
			}
			targets = append(targets, next...)
		}
		return r.graph.Index.UniqueBindingTargets(targets), nil
	}
	if len(s.Members) != 1 {
		return nil, nil
	}
	match := s.Members[0]
	f := r.graph.Scope.Files[match.Path]
	d := f.Declarations[match.Declaration]
	// A property can own an initializer body yet be overwritten before
	// the call. Only value flow can establish that the body still applies.
	if d.Kind == "method" && d.Accessor == "" {
		match.Confidence = match.Confidence.Weaker(ir.Constrained)
		return []bindingTarget{match.BindingTarget}, nil
	}
	if d.Kind == "field" && f.Values != nil {
		if source, ok := f.Values.WriteSources[d.NameSpan]; ok {
			return r.operand(ir.SourceLocation{Path: match.Path, Span: source})
		}
	}
	return nil, nil
}
