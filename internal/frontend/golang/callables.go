package golang

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
)

func callables(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	for _, path := range paths {
		f := g.Scope.Files[path]
		for call := range g.Scope.Resolution.CandidateCalls(f) {
			if err := ctx.Err(); err != nil {
				return err
			}
			at := ir.SourceLocation{Path: path, Span: call.CalleeSpan()}
			b := ir.CallableBinding{Basis: "package_function", Targets: g.Resolution.Names[at].Targets}
			if len(b.Targets) > 0 && g.Index.Entities[b.Targets[0].Ref].IsType() {
				continue
			}
			if call.Blocked {
				// A variable may have several assignments. Method values need
				// receiver selection, so only function operands are available now.
				b = ir.CallableBinding{Basis: "callable_binding"}
				// +spec=A literal binds by expression identity, never by its
				// shared func spelling or the last selector inside its body.
				// +link=component://docs/compiler/analysis.md#函数值绑定
				if literal := usage(call.Extension).Literal; literal.End != 0 && f.Values != nil {
					if i, ok := f.Values.FunctionLiterals[literal]; ok {
						b.Targets = append(b.Targets, ir.BindingTarget{Ref: ir.DeclarationRef(path, i), Confidence: ir.Constrained})
					}
				}
				for _, hint := range call.Targets {
					if hint.Kind != "function" {
						continue
					}
					for _, t := range g.Resolution.Names[ir.SourceLocation{Path: path, Span: hint.NameSpan}].Targets {
						if g.Index.Entities[t.Ref].IsType() {
							continue
						}
						t.Confidence = t.Confidence.Weaker(ir.Constrained)
						b.Targets = append(b.Targets, t)
					}
				}
				b.Targets = g.Index.UniqueBindingTargets(b.Targets)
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
