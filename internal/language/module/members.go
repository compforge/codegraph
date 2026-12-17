package module

import (
	"slices"

	"github.com/compforge/codegraph/internal/semantic"
	"github.com/compforge/codegraph/pkg"
)

// Static and instance members shadow inherited names independently.
// Resolve shadowing before selecting which kinds can supply the next type.
func (v *valueResolver) lookupMembers(t semantic.Type, name string) ([]semantic.MethodTarget, error) {
	for _, filter := range t.Filters {
		if slices.Contains(filter.Names, name) != filter.Include {
			return nil, nil
		}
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

// Name lookup resolves shadowing before the operation selects methods or data.
func memberBindings(files map[string]semantic.Facts, matches []semantic.MethodTarget, use pkg.RelationKind) []bindingTarget {
	var targets []bindingTarget
	for _, match := range matches {
		target := match.BindingTarget
		d := files[match.Path].Declarations[match.Declaration]
		kind := d.Kind
		if kind == "constant" && use != semantic.NameUse && use != pkg.Reads {
			continue
		}
		if kind == "method" {
			switch accessor(d) {
			case "get":
				if use == pkg.Writes || use == semantic.ReadWriteUse || use == semantic.CallTargetUse {
					continue
				}
			case "set":
				if use != pkg.Writes {
					continue
				}
			default:
				if use != semantic.CallTargetUse {
					continue
				}
			}
		}
		if match.Inherited || len(matches) > 1 || kind == "field" || kind == "method" {
			target.Confidence = target.Confidence.Weaker(semantic.Constrained)
		}
		targets = append(targets, target)
	}
	return targets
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
