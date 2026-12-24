package module

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

func (r Rules) Calls(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	return r.ResolveCalls(ctx, g, paths, limit, func(_ ir.SourceLocation, site *ir.CallSite, proofs []ir.UseBinding) error {
		return g.BindCall(site, limit, proofs...)
	})
}

// ResolveCalls separates classification from publication when the adapter
// must check assignments before accepting a selected declaration.
func (r Rules) ResolveCalls(ctx context.Context, g *ir.Graph, paths []string, limit int, accept func(ir.SourceLocation, *ir.CallSite, []ir.UseBinding) error) error {
	files := g.Scope.Files
	ns := &NamespaceIndex{g.Index, r.Policy}
	resolver := newCallableResolver(ctx, g)
	for _, path := range paths {
		f := files[path]
		for site, call := range g.CandidateCalls(f) {
			if err := ctx.Err(); err != nil {
				return err
			}
			at := ir.SourceLocation{Path: path, Span: call.CalleeSpan()}
			var proofs []ir.UseBinding
			var err error
			if selected := g.Selections[at]; selected.Known && len(call.Targets) > 0 && call.Targets[0].Kind == "method" {
				proofs, err = resolver.memberProofs(selected)
			} else {
				proofs, err = resolveCallTargets(ctx, f, call, g, site, ns, g.Remaining(limit))
				if err == nil && len(proofs) == 0 && !call.Blocked {
					proofs, err = resolver.callableProofs(at, call, site.Callee)
				}
			}
			if err != nil {
				return err
			}
			if len(proofs) > 0 {
				if err := accept(ir.SourceLocation{Path: path, Span: call.Span}, site, proofs); err != nil {
					return err
				}
				continue
			}

			site.Gap = "unresolved_call"
			// A shadowing local may hold a proven callable. Classify an
			// unknown local value only after checking callable evidence.
			_, state := f.Local(ir.Reference{Name: call.Name, Span: call.CalleeSpan(), Kind: ir.CallTargetUse})
			if !call.Imported && (call.Blocked || call.Receiver != "" || state == ir.Shadowed) {
				site.Gap = "dynamic_call"
			}
		}
	}
	return nil
}

// A method preserves its receiver evidence. A stored function instead
// needs a complete path from the selected property to its implementation.
func (r *callableResolver) memberProofs(s ir.Selection) ([]ir.UseBinding, error) {
	if methods := selectUse(r.graph.Scope.Files, s, pkg.Calls).Members; len(methods) > 0 {
		proofs := make([]ir.UseBinding, 0, len(methods))
		for _, match := range methods {
			basis := "receiver_binding"
			if match.Inherited {
				basis = "inherited_method"
			}
			proofs = append(proofs, ir.UseBinding{Target: match.Ref, Confidence: match.Confidence.Weaker(ir.Constrained), Basis: basis})
		}
		return proofs, nil
	}
	targets, err := r.memberTargets(s)
	return ir.CallableBinding{Targets: targets, Basis: "callable_binding"}.Proofs(), err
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
		return uniqueBindingTargets(targets), nil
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
