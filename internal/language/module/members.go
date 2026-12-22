package module

import (
	"slices"

	"github.com/compforge/codegraph/internal/analysis/inference"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// Static and instance members shadow inherited names independently.
// Resolve shadowing before selecting which kinds can supply the next type.
// The checker selects source members directly. A provider supplying only a
// receiver, or an adapter emitting value flow, still needs hierarchy lookup.
func (v *valueResolver) selectProperty(t ir.Type, name string, _ inference.ReadType) (ir.Selection, error) {
	matches, err := v.lookupMembers(t, name)
	if err != nil {
		return ir.Selection{}, err
	}
	s := ir.Selection{Known: true, Receiver: t, Members: matches}
	if len(matches) == 0 {
		_, s.BuiltinMethod, s.BuiltinProperty = v.libraryMember(t, name)
		if s.BuiltinMethod || s.BuiltinProperty != nil {
			s.MemberOrigin = pkg.OriginBuiltin
			if v.declarationID(t) != "" {
				s.MemberOrigin = pkg.OriginExternal
			}
		}
	}
	return s, nil
}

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
	if use == pkg.Calls && selection.Writes != nil {
		return ir.Selection{}
	}
	if len(selection.Parts) > 0 {
		out := selectCompoundUse(files, selection, use)
		if use == pkg.Reads {
			out.Writes = selection.Writes
		}
		return out
	}
	out := ir.Selection{Receiver: selection.Receiver, Known: selection.Known}
	if use == pkg.Reads || use == pkg.UsesType {
		out.BuiltinProperty = selection.BuiltinProperty
		out.Operand = selection.Operand
		out.OpenIndex = selection.OpenIndex
		out.Writes = selection.Writes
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
				switch use {
				case ir.CallTargetUse, pkg.Calls, pkg.UsesType, pkg.Reads, ir.NameUse:
				case pkg.Writes, ir.ReadWriteUse:
					if !d.ReplaceableMethod {
						continue
					}
				default:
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

// +spec=A fresh literal can lack a sibling's key. Only a read can
// consume that absence. A rejected operation never proves a key absent.
// +link=component://docs/analysis.md#对象字面量
func selectCompoundUse(files map[string]ir.Facts, selection ir.Selection, use pkg.RelationKind) ir.Selection {
	if selection.Optional && use != ir.NameUse && use != pkg.Reads && use != pkg.UsesType {
		return ir.Selection{}
	}
	out := ir.Selection{Receiver: selection.Receiver, Known: selection.Known, Optional: selection.Optional}
	seen := map[Ref]bool{}
	var open, named bool
	for _, part := range selection.Parts {
		selected := selectUse(files, part, use)
		if !selected.HasResult() {
			if selection.Optional && part.Known && (!part.HasResult() || selected.Optional) {
				continue
			}
			if selection.PartsKind() == ir.Union {
				return ir.Selection{}
			}
			continue
		}
		open = open || selected.OpenIndex
		named = named || !selected.OpenIndex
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
	// +spec=An open index supplies a fallback only when no constituent
	// of the intersection provides the key. A union needs every branch.
	// +link=component://docs/analysis.md#索引签名
	out.OpenIndex = open && !named
	if open && named && selection.PartsKind() == ir.Intersection {
		out.Parts = slices.DeleteFunc(out.Parts, func(p ir.Selection) bool { return p.OpenIndex })
	}
	return out
}

func accessor(d ir.Declaration) string {
	if d.Method != nil {
		return d.Method.Accessor
	}
	return ""
}
