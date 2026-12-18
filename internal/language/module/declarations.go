package module

import "github.com/compforge/codegraph/internal/semantic"

// +spec=All readers depend on the type at the original binding. Apply
// route evidence to the load without mutating the shared type.
// +link=component://docs/analysis.md#声明类型
func (v *valueResolver) bindingType(b semantic.NameBinding, read semantic.ReadType) semantic.TypeSet {
	confidence := semantic.Exact
	if len(b.Targets) == 1 && b.Targets[0].IsDeclaration() {
		target := b.Targets[0]
		d := v.files[target.Path].Declarations[target.Declaration]
		switch d.Kind {
		case "class":
			return semantic.TypeSet{v.classType(target)}
		case "enum":
			return semantic.TypeSet{{Symbol: v.namespaces.SymbolOf(target.Ref).ID, Confidence: target.Confidence, Layers: []semantic.TypeLayer{semantic.EnumValueLayer}}}
		}
		confidence = target.Confidence
	}
	if b.ValueSite.End == 0 {
		return nil
	}
	types := read(semantic.DeclarationTypeKey(b.ValueSite.Path, b.ValueSite.Span))
	if len(types) != 1 {
		return nil
	}
	t := types[0]
	t.Confidence = t.Confidence.Weaker(confidence)
	return semantic.TypeSet{t}
}
