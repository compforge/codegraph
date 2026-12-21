package golang

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
)

func calls(ctx context.Context, g *ir.Graph, names []string, limit int) error {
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
			b := g.Callables[ir.SourceLocation{Path: name, Span: call.CalleeSpan()}]
			if call.Blocked || len(supplement) == 0 {
				supplement = append(supplement, b.Proofs()...)
			}
			if len(supplement) > 0 {
				if err := g.BindCall(site, limit, supplement...); err != nil {
					return err
				}
			} else if call.Blocked {
				site.Gap = "dynamic_call"
			} else if !call.Builtin {
				site.Gap = "unresolved_call"
			}
		}
	}
	return nil
}
