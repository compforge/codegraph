package module

import (
	"github.com/compforge/codegraph/internal/compiler/analysis/inference"
	"github.com/compforge/codegraph/internal/compiler/ir"
)

// +spec=All readers depend on the type at the original binding. Apply
// route evidence to the load without mutating the shared type.
// +link=component://docs/compiler/analysis.md#声明类型
func (v *valueResolver) bindingType(b ir.NameBinding, read inference.ReadType) ir.TypeSet {
	confidence := ir.Exact
	if len(b.Targets) == 1 && b.Targets[0].IsDeclaration() {
		target := b.Targets[0]
		d := v.files[target.Path].Declarations[target.Declaration]
		if d.Kind == "function" || d.Callable {
			return ir.TypeSet{ir.Type{Symbol: v.namespaces.SymbolOf(target.Ref).ID, Confidence: target.Confidence}}
		}
		switch d.Kind {
		case "class":
			return ir.TypeSet{v.classType(target)}
		case "enum":
			return ir.TypeSet{v.enumType(target)}
		}
		confidence = target.Confidence
	}
	if b.ValueSite.End == 0 {
		return nil
	}
	types := read(ir.DeclarationTypeKey(b.ValueSite.Path, b.ValueSite.Span))
	if len(types) != 1 {
		return nil
	}
	t := types[0]
	t.Confidence = t.Confidence.Weaker(confidence)
	return ir.TypeSet{t}
}

func (v *valueResolver) enumType(target bindingTarget) ir.Type {
	return ir.Type{Symbol: v.namespaces.SymbolOf(target.Ref).ID, Confidence: target.Confidence, Layers: []ir.TypeLayer{ir.EnumValueLayer}}
}

func (v *valueResolver) classType(target bindingTarget) ir.Type {
	return ir.Type{Symbol: v.namespaces.SymbolOf(target.Ref).ID, Confidence: target.Confidence.Weaker(ir.Constrained), Layers: []ir.TypeLayer{ir.ClassValueLayer}}
}
