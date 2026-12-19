package module

import (
	"github.com/compforge/codegraph/internal/analysis/inference"
	"github.com/compforge/codegraph/internal/ir"
)

// +spec=All receiver reads in a body share one proof. Choose its source
// from syntax before reading the solver, so a pending contract cannot
// be replaced by the object's inferred shape.
// +link=component://docs/analysis.md#接收者绑定
func (v *valueResolver) receiverType(site ir.ExpressionKey, read inference.ReadType) (ir.TypeSet, error) {
	f := v.files[site.Path]
	binding := f.Values.Receivers[site.Span]
	t, err := v.resolveReceiver(f, site.Span, binding, read)
	if err == nil {
		t, err = v.evaluate(t, read)
	}
	if err != nil || !t.Known() {
		return nil, err
	}
	t.Confidence = t.Confidence.Weaker(ir.Constrained)
	return ir.TypeSet{t}, nil
}

func (v *valueResolver) resolveReceiver(f ir.Facts, owner ir.Span, binding ir.ReceiverBinding, read inference.ReadType) (ir.Type, error) {
	if binding.Parameter != nil {
		return v.declared(f, *binding.Parameter, read)
	}
	if binding.Class.End != 0 {
		i := ir.EnclosingDeclaration(f, binding.Class)
		if i < 0 || f.Declarations[i].Kind != "class" || f.Declarations[i].NameSpan != binding.Class {
			return ir.Type{}, nil
		}
		class := ir.DeclarationRef(f.Path, i)
		t := ir.Type{Symbol: v.namespaces.SymbolOf(class).ID, Confidence: ir.Constrained}
		if binding.Static {
			t.Layers = []ir.TypeLayer{ir.ClassValueLayer}
		}
		return t, nil
	}
	if f.Values.Contexts[owner].Kind != 0 {
		contract, err := v.readType(ir.ExpectedTypeKey(f.Path, owner), read)
		if err != nil || !contract.Known() {
			return ir.Type{}, err
		}
		if parameter, ok := v.receiverParameter(contract); ok {
			t, err := v.readType(parameter, read)
			if err != nil {
				return ir.Type{}, err
			}
			return v.instantiate(t, contract.Bindings, read)
		}
	}
	if binding.Object.End == 0 {
		return ir.Type{}, nil
	}
	source := ir.ExpressionKey{Path: f.Path, Span: binding.Object}
	if f.Values.Contexts[binding.Object].Kind != 0 {
		source.Role = ir.ExpectedType
	}
	t, err := v.readType(source, read)
	t.Nullable = false
	return t, err
}

func (v *valueResolver) receiverParameter(contract ir.Type) (ir.ExpressionKey, bool) {
	key := contract.Structural
	if ref := contract.Symbol.Anchor; ref.IsDeclaration() {
		key = ir.ExpressionKey{Path: ref.Path, Span: v.files[ref.Path].Declarations[ref.Declaration].Span}
	}
	key.Role = ir.ReceiverType
	flow := v.files[key.Path].Values
	return key, flow != nil && flow.Receivers[key.Span].Parameter != nil
}
