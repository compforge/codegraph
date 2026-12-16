package module

import (
	"context"

	"github.com/compforge/codegraph/internal/analysis"
)

func (r rules) calls(ctx context.Context, g *analysis.SemanticGraph, paths []string, limit int) error {
	files := g.Scope.Files
	methods := r.methods(g)
	for _, path := range paths {
		f := files[path]
		for site, call := range g.CandidateCalls(f) {
			if err := ctx.Err(); err != nil {
				return err
			}
			proofs, err := resolveCallTargets(ctx, f, call, files, site, methods, g.Remaining(limit))
			if err != nil {
				return err
			}
			if len(proofs) > 0 {
				if err := g.BindCall(site, limit, proofs...); err != nil {
					return err
				}
				continue
			}
			basis := "lexical_binding"
			if call.Imported {
				basis = "imported_binding"
			}
			var targets []bindingTarget
			if site.Callee != nil && site.Callee.Basis == basis {
				targets = site.Callee.Targets
			} else if call.Imported {
				binder := moduleBinder{ctx, files, g.Remaining(limit), methods.namespaces}
				targets, _, err = binder.useTargets(f, call.Name, call.Receiver, call.Span)
				if err != nil {
					return err
				}
			}
			if !call.Imported && call.Blocked {
				site.Gap = "dynamic_call"
				continue
			}
			for _, t := range targets {
				if !t.IsDeclaration() {
					continue
				}
				d := files[t.Path].Declarations[t.Declaration]
				if d.Kind != "function" && !d.Callable {
					continue
				}
				if err := g.BindCall(site, limit, analysis.TargetProof{Target: t.Ref, Confidence: t.Confidence, Basis: basis}); err != nil {
					return err
				}
			}
			if len(site.Targets) == 0 {
				site.Gap = "unresolved_call"
				if !call.Imported && call.Receiver != "" {
					site.Gap = "dynamic_call"
				}
			}
		}
	}
	return nil
}
