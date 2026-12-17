package module

import (
	"github.com/compforge/codegraph/internal/semantic"
	"github.com/compforge/codegraph/pkg"
)

// Static and instance members shadow inherited names independently.
// Resolve shadowing before selecting which kinds can supply the next type.
func (v *valueResolver) lookupMembers(t semantic.Type, name string) ([]semantic.MethodTarget, error) {
	if !t.AllowsMember(name) {
		return nil, nil
	}
	static := wrappedBy(t, semantic.ClassValueLayer)
	enum := wrappedBy(t, semantic.EnumValueLayer)
	if len(t.Layers) != 0 && !static && !enum {
		return nil, nil
	}
	if path := t.Structural.Path; path != "" {
		indices := v.files[path].Values.Objects[t.Structural.Span][name]
		if len(indices) > v.limit {
			return nil, semantic.ErrEdgeLimit
		}
		var matches []semantic.MethodTarget
		for _, i := range indices {
			matches = append(matches, semantic.MethodTarget{BindingTarget: bindingTarget{Ref: semantic.DeclarationRef(path, i), Confidence: t.Confidence}})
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
func selectUse(files map[string]semantic.Facts, selection semantic.Selection, use pkg.RelationKind) semantic.Selection {
	if len(selection.Parts) > 0 {
		return selectCompoundUse(files, selection, use)
	}
	out := semantic.Selection{Receiver: selection.Receiver, Known: selection.Known}
	for _, match := range selection.Members {
		d := files[match.Path].Declarations[match.Declaration]
		kind := d.Kind
		// A callee token may read a function-valued field. Only method
		// declarations supply dispatch targets for the call itself.
		if use == pkg.Calls && kind != "method" {
			continue
		}
		if kind == "constant" && use != semantic.NameUse && use != pkg.Reads {
			continue
		}
		if kind == "method" {
			switch accessor(d) {
			case "get":
				if use == pkg.Writes || use == semantic.ReadWriteUse || use == semantic.CallTargetUse || use == pkg.Calls {
					continue
				}
			case "set":
				if use != pkg.Writes {
					continue
				}
			default:
				if use != semantic.CallTargetUse && use != pkg.Calls {
					continue
				}
			}
		}
		if match.Inherited || len(selection.Members) > 1 || kind == "field" || kind == "method" {
			match.Confidence = match.Confidence.Weaker(semantic.Constrained)
		}
		out.Members = append(out.Members, match)
	}
	return out
}

func selectCompoundUse(files map[string]semantic.Facts, selection semantic.Selection, use pkg.RelationKind) semantic.Selection {
	out := semantic.Selection{Receiver: selection.Receiver, Known: selection.Known}
	seen := map[Ref]bool{}
	for _, part := range selection.Parts {
		selected := selectUse(files, part, use)
		if len(selected.Members) == 0 {
			if selection.Receiver.Compound.Kind == semantic.Union {
				return semantic.Selection{}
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

func accessor(d semantic.Declaration) string {
	if d.Method != nil {
		for _, m := range d.Method.Modifiers {
			if m.NodeType == "get" || m.NodeType == "set" {
				return m.NodeType
			}
		}
	}
	return ""
}
