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
	return v.graph.Hierarchy.LookupMember(v.ctx, roots, name, func(r Ref) bool {
		f := v.files[r.Path]
		d := f.Declarations[r.Declaration]
		if d.Kind == "property" {
			return !static
		}
		return (d.Kind == "field" || d.Kind == "method") && f.Values != nil && f.Values.Static[d.NameSpan] == static
	}, v.limit)
}

// The worklist may improve the receiver proof. Reuse a selection only
// while the exact input, including confidence, remains unchanged.
func (v *valueResolver) selectMember(at semantic.SourceLocation, input semantic.Type, name string) ([]semantic.MethodTarget, error) {
	if s := v.graph.Selections[at]; s.Known && s.Receiver.SameType(input) && s.Receiver.Confidence == input.Confidence {
		return s.Members, nil
	}
	members, err := v.lookupMembers(input, name)
	if err == nil && at.End > at.Start {
		v.graph.Selections[at] = semantic.Selection{Receiver: input, Known: true, Members: members}
	}
	return members, err
}

// Name lookup resolves shadowing before the operation selects methods or data.
func memberBindings(files map[string]semantic.Facts, matches []semantic.MethodTarget, use pkg.RelationKind) []bindingTarget {
	var targets []bindingTarget
	for _, match := range matches {
		target := match.BindingTarget
		d := files[match.Path].Declarations[match.Declaration]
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
