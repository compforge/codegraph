package module

import (
	"github.com/compforge/codegraph/internal/analysis/inference"
	"github.com/compforge/codegraph/internal/analysis/types"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

func (v *valueResolver) selectProperty(t ir.Type, name string, read inference.ReadType) (ir.Selection, error) {
	lookup := types.ObjectLookup{
		Projection: v.projection(read), Properties: v.properties, Members: v.lookupMembers,
		Literal: func(site ir.ExpressionKey) (ir.ObjectLiteral, bool) {
			obj, ok := v.files[site.Path].Values.Literals[site.Span]
			return obj, ok
		},
	}
	selected, err := lookup.Select(t, name)
	if err != nil || !selected.Known || selected.HasResult() {
		return selected, err
	}
	index, err := v.indexSelection(t, ir.String, name)
	if err != nil || index.Known {
		return index, err
	}
	return selected, nil
}

// Static and instance members shadow inherited names independently.
// Resolve shadowing before selecting which kinds can supply the next type.
func (v *valueResolver) lookupMembers(t ir.Type, name string) ([]ir.MethodTarget, error) {
	if !t.AllowsMember(name) {
		return nil, nil
	}
	static := wrappedBy(t, ir.ClassValueLayer)
	enum := wrappedBy(t, ir.EnumValueLayer)
	if len(t.Layers) != 0 && !static && !enum {
		return nil, nil
	}
	if path := t.Structural.Path; path != "" {
		indices := v.files[path].Values.Objects[t.Structural.Span][name]
		if len(indices) > v.limit {
			return nil, ir.ErrEdgeLimit
		}
		var matches []ir.MethodTarget
		for _, i := range indices {
			matches = append(matches, ir.MethodTarget{BindingTarget: bindingTarget{Ref: ir.DeclarationRef(path, i), Confidence: t.Confidence}})
		}
		return matches, nil
	}
	if !t.Symbol.Anchor.IsDeclaration() {
		return nil, nil
	}
	roots := []bindingTarget{{Ref: t.Symbol.Anchor, Confidence: t.Confidence}}
	return v.graph.Hierarchy.LookupMember(v.ctx, roots, name, func(r Ref) bool {
		f := v.files[r.Path]
		d := f.Declarations[r.Declaration]
		if enum {
			return d.Kind == "constant" && d.Parent >= 0 && f.Declarations[d.Parent].Kind == "enum"
		}
		if d.Kind == "property" {
			return !static
		}
		return (d.Kind == "field" || d.Kind == "method") && isStatic(f, d) == static
	}, v.limit)
}

// +spec=Check the operation before combining branches. A name shared by a
// field and a method does not establish a callable on a union.
// +link=component://docs/languages.md
func selectUse(files map[string]ir.Facts, selection ir.Selection, use pkg.RelationKind) ir.Selection {
	if len(selection.Parts) > 0 {
		return selectCompoundUse(files, selection, use)
	}
	out := ir.Selection{Receiver: selection.Receiver, Known: selection.Known}
	if use == pkg.Reads || use == pkg.UsesType {
		out.Operand = selection.Operand
	}
	switch use {
	case pkg.Reads, pkg.Writes, ir.ReadWriteUse, ir.CallTargetUse, pkg.UsesType, ir.NameUse:
		out.Property = selection.Property
	}
	for _, match := range selection.Members {
		d := files[match.Path].Declarations[match.Declaration]
		kind := d.Kind
		// A callee token may read a function-valued field. Only method
		// declarations supply dispatch targets for the call itself.
		if use == pkg.Calls && kind != "method" {
			continue
		}
		if kind == "constant" && use != ir.NameUse && use != pkg.Reads {
			continue
		}
		if kind == "method" {
			switch accessor(d) {
			case "get":
				if use == pkg.Writes || use == ir.ReadWriteUse || use == pkg.Calls {
					continue
				}
			case "set":
				if use != pkg.Writes {
					continue
				}
			default:
				if use != ir.CallTargetUse && use != pkg.Calls && use != pkg.UsesType && use != pkg.Reads && use != ir.NameUse {
					continue
				}
			}
		}
		if match.Inherited || len(selection.Members) > 1 || kind == "field" || kind == "method" {
			match.Confidence = match.Confidence.Weaker(ir.Constrained)
		}
		out.Members = append(out.Members, match)
	}
	return out
}

func selectCompoundUse(files map[string]ir.Facts, selection ir.Selection, use pkg.RelationKind) ir.Selection {
	out := ir.Selection{Receiver: selection.Receiver, Known: selection.Known}
	seen := map[Ref]bool{}
	for _, part := range selection.Parts {
		selected := selectUse(files, part, use)
		if !selected.HasResult() {
			if selection.Receiver.Compound.Kind == ir.Union {
				return ir.Selection{}
			}
			continue
		}
		// Keep each receiver for result inference even when two paths
		// share a declaration instantiated with different type arguments.
		out.Parts = append(out.Parts, selected)
		for _, m := range selected.Members {
			if !seen[m.Ref] {
				seen[m.Ref] = true
				out.Members = append(out.Members, m)
			}
		}
	}
	return out
}

func accessor(d ir.Declaration) string {
	if d.Method != nil {
		for _, m := range d.Method.Modifiers {
			if m.NodeType == "get" || m.NodeType == "set" {
				return m.NodeType
			}
		}
	}
	return ""
}
