package module

import (
	"context"

	"github.com/compforge/codegraph/internal/semantic"
)

func (r Rules) references(ctx context.Context, g *semantic.Graph, paths []string, limit int) error {
	for _, path := range paths {
		f := g.Scope.Files[path]
		for _, i := range g.MemberUses[path] {
			if err := ctx.Err(); err != nil {
				return err
			}
			ref := f.References[i]
			selected := g.Selections[semantic.SourceLocation{Path: path, Span: ref.Span}]
			b := semantic.ReferenceBinding{Reason: "receiver_type_unknown"}
			if selected.Known {
				b = semantic.ReferenceBinding{Targets: memberBindings(g.Scope.Files, selected.Members, ref.Kind), Basis: "typed_member", Reason: "member_not_bound"}
			}
			if err := g.Bind(f, i, b, limit); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}
