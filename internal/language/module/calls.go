package module

import (
	"context"
	"slices"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

func (r Rules) Calls(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	files := g.Scope.Files
	ns := &NamespaceIndex{g.Index, r.Policy}
	resolver := callableResolver{ctx: ctx, graph: g, cache: make(map[ir.SourceLocation]ir.CallableBinding), selections: g.Selections}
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
					proofs, err = resolver.callableProofs(g.Callables[at])
				}
			}
			if err != nil {
				return err
			}
			if len(proofs) > 0 {
				if err := g.BindCall(site, limit, proofs...); err != nil {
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
	if s.Writes == nil {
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
	}
	targets, err := r.memberTargets(s)
	return ir.CallableBinding{Targets: targets, Basis: "callable_binding"}.Proofs(), err
}

// Signatures may be complete even if a field or getter leaves one
// dispatch target unknown. Do not publish a partial set in that case.
func (r *callableResolver) callableProofs(b ir.CallableBinding) ([]ir.UseBinding, error) {
	if len(b.Operands) == 0 {
		return b.Proofs(), nil
	}
	targets := append([]bindingTarget(nil), b.Targets...)
	for _, at := range b.Operands {
		source, err := r.operand(at)
		if err != nil || len(source.Targets) == 0 {
			return nil, err
		}
		if err := r.graph.ChargeFlow(len(source.Targets)); err != nil {
			return nil, err
		}
		targets = append(targets, source.Targets...)
	}
	b.Targets = uniqueBindingTargets(targets)
	return b.Proofs(), nil
}

// +spec=Every reaching write and every union alternative must identify
// a callable. Property reads keep their own target even on an overwrite.
// +link=component://docs/analysis.md#属性中的函数值
func (r *callableResolver) memberTargets(s ir.Selection) ([]bindingTarget, error) {
	if writes := s.Writes; writes != nil {
		b, err := r.join(writes.Path, writes.Sites)
		if err != nil || len(b.Targets) == 0 || !writes.Initial {
			return b.Targets, err
		}
		s.Writes = writes.Prior
		prior, err := r.memberTargets(s)
		if err != nil || len(prior) == 0 {
			return nil, err
		}
		if err := r.graph.ChargeFlow(len(prior) + len(b.Targets)); err != nil {
			return nil, err
		}
		return uniqueBindingTargets(slices.Concat(prior, b.Targets)), nil
	}
	if s.Optional {
		return nil, nil
	}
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
	if s.Property != nil && s.Operand.Path != "" {
		b, err := r.operand(ir.SourceLocation{Path: s.Operand.Path, Span: s.Operand.Span})
		return b.Targets, err
	}
	if len(s.Members) != 1 {
		return nil, nil
	}
	match := s.Members[0]
	f := r.graph.Scope.Files[match.Path]
	d := f.Declarations[match.Declaration]
	if (d.Kind == "method" || d.Kind == "property" && d.Callable) && accessor(d) == "" {
		match.Confidence = match.Confidence.Weaker(ir.Constrained)
		return []bindingTarget{match.BindingTarget}, nil
	}
	if d.Kind == "field" && f.Values != nil {
		if source, ok := f.Values.WriteSources[d.NameSpan]; ok {
			b, err := r.operand(ir.SourceLocation{Path: match.Path, Span: source})
			return b.Targets, err
		}
	}
	return nil, nil
}
