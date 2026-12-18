package module

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
)

func (r Rules) references(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	for _, path := range paths {
		f := g.Scope.Files[path]
		for _, i := range g.MemberUses[path] {
			if err := ctx.Err(); err != nil {
				return err
			}
			ref := f.References[i]
			selected := g.Selections[ir.SourceLocation{Path: path, Span: ref.Span}]
			b := ir.ReferenceBinding{Reason: "receiver_type_unknown"}
			if selected.Known {
				b = ir.ReferenceBinding{Basis: "typed_member", Reason: "member_not_bound"}
				for _, match := range selectUse(g.Scope.Files, selected, ref.UseKind()).Members {
					b.Targets = append(b.Targets, match.BindingTarget)
				}
			}
			if err := g.Bind(f, i, b, limit); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}
