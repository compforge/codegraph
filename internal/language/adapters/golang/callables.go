package golang

import (
	"context"

	"github.com/compforge/codegraph/internal/semantic"
)

func callables(ctx context.Context, g *semantic.Graph, paths []string, limit int) error {
	for _, path := range paths {
		for call := range g.Scope.Files[path].CandidateCalls {
			if err := ctx.Err(); err != nil {
				return err
			}
			at := semantic.SourceLocation{Path: path, Span: call.NameSpan}
			b := semantic.CallableBinding{Basis: "package_function", Targets: g.Names[at].Targets}
			if call.Blocked {
				// A variable may have several assignments. Method values need
				// receiver selection, so only function operands are available now.
				b = semantic.CallableBinding{Basis: "callable_binding"}
				for _, hint := range call.Targets {
					if hint.Kind != "function" {
						continue
					}
					for _, t := range g.Names[semantic.SourceLocation{Path: path, Span: hint.NameSpan}].Targets {
						t.Confidence = t.Confidence.Weaker(semantic.Constrained)
						b.Targets = append(b.Targets, t)
					}
				}
				b.Targets = semantic.UniqueBindingTargets(b.Targets)
			} else if call.Receiver != "" {
				b.Basis = "imported_function"
			}
			if err := g.BindCallable(at, b, limit); err != nil {
				return err
			}
		}
	}
	return nil
}
