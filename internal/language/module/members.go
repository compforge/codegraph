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
	if len(t.Layers) != 0 && !static {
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
	return v.members.LookupMember(v.ctx, roots, name, func(r Ref) bool {
		f := v.files[r.Path]
		d := f.Declarations[r.Declaration]
		if d.Kind == "property" {
			return !static
		}
		return (d.Kind == "field" || d.Kind == "method") && f.Values != nil && f.Values.Static[d.NameSpan] == static
	}, v.limit)
}

// +spec=A known receiver rules out unrelated same-name methods, even when it has no such member.
// +link=component://docs/languages.md
func (v *valueResolver) receiverMembers(f semantic.Facts, at semantic.Span, name string) ([]semantic.MethodTarget, bool, error) {
	if f.Values == nil {
		return nil, false, nil
	}
	span, ok := f.MemberReceivers[at]
	if !ok {
		return nil, false, nil
	}
	types := v.read(semantic.ExpressionKey{Path: f.Path, Span: span})
	if len(types) != 1 {
		return nil, false, nil
	}
	matches, err := v.lookupMembers(types[0], name)
	return matches, true, err
}

// Name lookup resolves shadowing before the operation selects methods or data.
func (v *valueResolver) memberBindings(matches []semantic.MethodTarget, use pkg.RelationKind) []bindingTarget {
	var targets []bindingTarget
	for _, match := range matches {
		target := match.BindingTarget
		d := v.files[match.Path].Declarations[match.Declaration]
		kind := d.Kind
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
