package module

import (
	"context"

	"github.com/compforge/codegraph/internal/compiler/analysis/binding"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

func (r Rules) References(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	for _, path := range paths {
		f := g.Scope.Files[path]
		for _, i := range g.Preparation.MemberUses[path] {
			if err := ctx.Err(); err != nil {
				return err
			}
			ref := f.References[i]
			at := ir.SourceLocation{Path: path, Span: ref.Span}
			// +spec=The selector names a declaration even when several
			// different values reach it. Dispatch still uses Selections.
			// +link=component://docs/compiler/analysis.md#属性中的函数值
			selected := g.Selections[at]
			switch ref.UseKind() {
			case ir.NameUse, pkg.Reads, pkg.Writes, ir.ReadWriteUse, ir.CallTargetUse:
				if declaration, ok := g.Preparation.PropertyReferences[at]; ok {
					// Keep demanded literal keys as declarations even when
					// only the shared field is a reference target.
					if selected.ProjectedOperand {
						values := binding.SelectUse(g.Scope.Files, selected, ref.UseKind())
						materializeProperties(g.Index, values, ref.Name, nil)
					}
					selected = declaration
				}
			}
			b := ir.ReferenceBinding{Reason: "receiver_type_unknown"}
			if selected.Known {
				b = ir.ReferenceBinding{Basis: "typed_member", Reason: "member_not_bound"}
				// A type query looks up the value declaration, but this
				// selector contributes only a type dependency.
				if ref.TypeQuery {
					b.Operation = pkg.UsesType
				}
				use := binding.SelectUse(g.Scope.Files, selected, ref.UseKind())
				for _, match := range use.Members {
					b.Targets = append(b.Targets, match.BindingTarget)
				}
				materializeProperties(g.Index, use, ref.Name, &b.Targets)
				if err := g.Index.Err(); err != nil {
					return err
				}
				if len(b.Targets) > 1 && len(b.Targets) > len(use.Members) {
					b.Targets = g.Index.UniqueBindingTargets(b.Targets)
				}
			} else if g.Preparation.DynamicReceivers[at] {
				b.Reason = "dynamic_receiver"
			}
			if err := g.Bind(f, i, b, limit); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}

// Materialize only after every required union branch has passed binding.SelectUse.
// Different instantiations or spreads can lead back to the same key.
func materializeProperties(index *ir.Index, s ir.Selection, name string, targets *[]ir.BindingTarget) {
	if s.Property != nil {
		ref := index.LiteralProperty(*s.Property, name)
		if targets != nil {
			*targets = append(*targets, ir.BindingTarget{
				Ref:        ref,
				Confidence: s.Receiver.Confidence.Weaker(ir.Constrained),
			})
		}
	}
	for _, part := range s.Parts {
		materializeProperties(index, part, name, targets)
	}
}
