package golang

import (
	"context"

	"github.com/compforge/codegraph/internal/semantic"
)

func calls(ctx context.Context, g *semantic.Graph, names []string, limit int) error {
	files := g.Scope.Files
	methods := methodsFor(g)
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		f := files[name]
		for site, call := range g.CandidateCalls(f) {
			if err := ctx.Err(); err != nil {
				return err
			}
			supplement, err := resolveCallTargets(ctx, f, call, files, methods, g.Remaining(limit))
			if err != nil {
				return err
			}
			if len(supplement) > 0 {
				if err := g.BindCall(site, limit, supplement...); err != nil {
					return err
				}
				continue
			}
			if call.Blocked {
				site.Gap = "dynamic_call"
				continue
			}
			basis := "imported_function"
			if call.Receiver == "" {
				basis = "package_function"
			}
			candidates := g.Names[semantic.SourceLocation{Path: f.Path, Span: call.NameSpan}].Targets
			if len(candidates) == 0 {
				if !call.Builtin {
					site.Gap = "unresolved_call"
				}
				continue
			}
			for _, target := range candidates {
				if err := g.BindCall(site, limit, semantic.TargetProof{Target: target.Ref, Confidence: target.Confidence, Basis: basis}); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
