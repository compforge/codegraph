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

// A type declaration in Go cannot provide a runtime value. Other languages
// can use the same declaration as both a type and a value.
func typeRoles(ctx context.Context, g *semantic.Graph, paths []string, _ int) error {
	for _, path := range paths {
		for _, u := range g.Uses[path] {
			if err := ctx.Err(); err != nil {
				return err
			}
			if (u.Form != semantic.NameUse && u.Form != semantic.CompositeKeyUse) || g.Plan.DeferName(path, u) {
				continue
			}
			for i := range u.Bindings {
				b := &u.Bindings[i]
				if b.Roles == 0 && g.Index.Entities[b.Target].IsType() {
					b.Roles = semantic.RoleType
				}
			}
		}
	}
	return nil
}
