package module

import (
	"github.com/compforge/codegraph/internal/compiler/analysis/binding"
	"github.com/compforge/codegraph/internal/ir"
)

// Static and instance members shadow inherited names independently.
// Resolve shadowing before selecting which kinds can supply the next type.
// The checker selects source members directly. A provider supplying only a
// receiver, or an adapter emitting value flow, still needs hierarchy lookup.
func (v *valueResolver) selectProperty(t ir.Type, name string) (ir.Selection, error) {
	matches, err := v.lookupMembers(t, name)
	if err != nil {
		return ir.Selection{}, err
	}
	return ir.Selection{Known: true, Receiver: t, Members: matches}, nil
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
	if !t.Symbol.Anchor.IsDeclaration() {
		return nil, nil
	}
	roots := []bindingTarget{{Ref: t.Symbol.Anchor, Confidence: t.Confidence}}
	return v.graph.Resolution.Hierarchy.LookupMember(v.ctx, roots, name, func(r Ref) bool {
		f := v.files[r.Path]
		d := f.Declarations[r.Declaration]
		if enum {
			return d.Kind == "constant" && d.Parent >= 0 && f.Declarations[d.Parent].Kind == "enum"
		}
		if d.Kind == "property" {
			return !static
		}
		return (d.Kind == "field" || d.Kind == "method") && binding.IsStatic(f, d) == static
	}, v.limit)
}
