package golang

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
)

func references(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	for _, path := range paths {
		f := g.Scope.Files[path]
		for _, i := range g.MemberUses[path] {
			if err := ctx.Err(); err != nil {
				return err
			}
			ref := f.References[i]
			selected := g.Selections[ir.SourceLocation{Path: path, Span: ref.Span}]
			b := ir.ReferenceBinding{Basis: "receiver_type"}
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
			b := g.CalleeAt(path, call.CalleeSpan())
			if b != nil && len(b.Targets) == 1 && g.Index.Entities[b.Targets[0].Ref].IsType() {
				b.Operation = ir.TypeConversion
			}
		}
	}
	return ctx.Err()
}

// A type declaration in Go cannot provide a runtime value. Other languages
// can use the same declaration as both a type and a value.
func typeRoles(ctx context.Context, g *ir.Graph, paths []string, _ int) error {
	for _, path := range paths {
		for _, u := range g.Uses[path] {
			if err := ctx.Err(); err != nil {
				return err
			}
			if (u.Form != ir.NameUse && u.Form != ir.CompositeKeyUse) || g.Plan.DeferName(path, u) {
				continue
			}
			for i := range u.Bindings {
				b := &u.Bindings[i]
				if b.Roles == 0 && g.Index.Entities[b.Target].IsType() {
					b.Roles = ir.RoleType
				}
			}
		}
	}
	return nil
}
