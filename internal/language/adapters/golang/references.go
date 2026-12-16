package golang

import (
	"context"

	"github.com/compforge/codegraph/internal/semantic"
)

func references(ctx context.Context, g *semantic.Graph, paths []string, limit int) error {
	for _, path := range paths {
		f := g.Scope.Files[path]
		for _, i := range g.MemberUses[path] {
			if err := ctx.Err(); err != nil {
				return err
			}
			ref := f.References[i]
			selected := g.Selections[semantic.SourceLocation{Path: path, Span: ref.Span}]
			b := semantic.ReferenceBinding{Basis: "receiver_type"}
			for _, member := range selected.Members {
				b.Targets = append(b.Targets, member.BindingTarget)
			}
			if err := g.Bind(f, i, b, limit); err != nil {
				return err
			}
		}
		// +spec=A Go callee bound to a single type denotes a conversion.
		// +link=component://docs/languages.md#go
		for _, call := range f.Calls {
			if err := ctx.Err(); err != nil {
				return err
			}
			b := g.CalleeAt(path, call.NameSpan)
			if b != nil && len(b.Targets) == 1 && g.Index.Entities[b.Targets[0].Ref].IsType() {
				b.Operation = semantic.TypeConversion
			}
		}
	}
	return ctx.Err()
}
