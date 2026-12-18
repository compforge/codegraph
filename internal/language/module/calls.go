package module

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

func (r Rules) calls(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	files := g.Scope.Files
	ns := &NamespaceIndex{g.Index, r.Policy}
	for _, path := range paths {
		f := files[path]
		for site, call := range g.CandidateCalls(f) {
			if err := ctx.Err(); err != nil {
				return err
			}
			proofs, err := resolveCallTargets(ctx, f, call, g, site, ns, g.Remaining(limit))
			if err != nil {
				return err
			}
			if len(proofs) == 0 && !call.Blocked {
				binding := g.Callables[ir.SourceLocation{Path: path, Span: call.NameSpan}]
				proofs = callableProofs(g, binding)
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
			_, state := f.Local(ir.Reference{Name: call.Name, Span: call.NameSpan, Kind: ir.CallTargetUse})
			if !call.Imported && (call.Blocked || call.Receiver != "" || state == ir.Shadowed) {
				site.Gap = "dynamic_call"
			}
		}
	}
	return nil
}

// Signatures may be complete even if a field or getter leaves one
// dispatch target unknown. Do not publish a partial set in that case.
func callableProofs(g *ir.Graph, b ir.CallableBinding) []ir.UseBinding {
	if len(b.Operands) == 0 {
		return b.Proofs()
	}
	targets := make([]bindingTarget, 0, b.SourceCount())
	targets = append(targets, b.Targets...)
	for _, at := range b.Operands {
		at.Span = g.Scope.Files[at.Path].Values.Values[at.Span].Selector
		selected := selectUse(g.Scope.Files, g.Selections[at], pkg.Calls)
		if len(selected.Members) != 1 {
			return nil
		}
		targets = append(targets, selected.Members[0].BindingTarget)
	}
	b.Targets = uniqueBindingTargets(targets)
	return b.Proofs()
}
