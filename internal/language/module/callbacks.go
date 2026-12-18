package module

import (
	"github.com/compforge/codegraph/internal/analysis/inference"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +spec=Expected types flow through expression sites independently of values.
// Only an unannotated parameter consumes its context as a declaration type.
// +link=component://docs/analysis.md#上下文类型
func (v *valueResolver) expectedType(f ir.Facts, edge ir.TypeContext, read inference.ReadType, member inference.ReadMember) (ir.TypeSet, error) {
	var t ir.Type
	var err error
	switch edge.Kind {
	case 0:
		return nil, nil
	case ir.AnnotationContext:
		t, err = v.declared(f, *edge.Annotation, read)
	case ir.ArgumentContext:
		t, err = v.argumentContext(f, edge, read, member)
	default:
		parents := read(ir.ExpectedTypeKey(f.Path, edge.Parent))
		if len(parents) != 1 {
			return nil, nil
		}
		parent := parents[0]
		switch edge.Kind {
		case ir.ParameterContext:
			t, err = v.functionParameter(parent, edge.Slot, read)
		case ir.MemberContext:
			t, err = v.memberContext(parent, edge.Member, read)
		case ir.ElementContext:
			t, err = v.projection(read).Binding(parent, edge.Slot)
		case ir.ReturnContext:
			if len(parent.Layers) == 0 {
				t, err = v.signatureProjection(parent, ir.ReturnType, read)
			}
		case ir.TransparentContext:
			t = parent
		}
		t.Confidence = t.Confidence.Weaker(parent.Confidence)
	}
	if err == nil {
		t, err = v.evaluate(t, read)
	}
	if err != nil || !t.Known() {
		return nil, err
	}
	t.Confidence = t.Confidence.Weaker(ir.Constrained)
	return ir.TypeSet{t}, nil
}

func (v *valueResolver) argumentContext(f ir.Facts, edge ir.TypeContext, read inference.ReadType, member inference.ReadMember) (ir.Type, error) {
	call := f.Values.Values[edge.Parent]
	callee, receiver, err := v.callSignature(f, call, read, member)
	if err != nil {
		return ir.Type{}, err
	}
	if model, ok := v.libraryMethod(receiver, call.Name); ok && edge.Slot == 0 && len(model.Callback.Parameters) > 0 {
		return ir.Type{Intrinsic: ir.Callback, TypeReference: ir.TypeReference{Operands: model.Callback.Parameters}, Bindings: libraryBindings(receiver), Confidence: receiver.Confidence}, nil
	}
	callee = v.atCall(callee, ir.SourceLocation{Path: f.Path, Span: call.Application})
	t, err := v.functionParameter(callee, edge.Slot, read)
	t.Confidence = t.Confidence.Weaker(callee.Confidence)
	return t, err
}

func (v *valueResolver) functionParameter(contract ir.Type, position int, read inference.ReadType) (ir.Type, error) {
	if len(contract.Layers) != 0 || len(contract.Filters) != 0 {
		return ir.Type{}, nil
	}
	if contract.Intrinsic == ir.Callback {
		return v.projection(read).Argument(contract, position)
	}
	if ref := contract.Symbol.Anchor; ref.IsDeclaration() {
		return v.instantiate(v.graph.Signatures[ref].Parameter(position), contract.Bindings, read)
	}
	params, err := v.signatureProjection(contract, ir.ParameterTypes, read)
	if err != nil || !params.Known() {
		return ir.Type{}, err
	}
	return v.projection(read).Argument(params, position)
}

func (v *valueResolver) memberContext(owner ir.Type, name string, read inference.ReadType) (ir.Type, error) {
	if len(owner.Layers) != 0 {
		return ir.Type{}, nil
	}
	selected, err := v.inference().Lookup(owner, name, read)
	if err != nil || !selected.Known {
		return ir.Type{}, err
	}
	use := selectUse(v.files, selected, pkg.UsesType)
	// Preserve the defining constituent's type arguments. Two paths to
	// the same declaration can carry incompatible instantiations.
	for len(use.Parts) == 1 {
		use = use.Parts[0]
	}
	if len(use.Parts) != 0 || len(use.Members) != 1 {
		return ir.Type{}, nil
	}
	m := use.Members[0]
	source := v.files[m.Path]
	decl := source.Declarations[m.Declaration]
	if source.Values == nil || decl.Method != nil && len(decl.Method.TypeParameters) > 0 {
		return ir.Type{}, nil
	}
	if use.Receiver.Structural.Path == "" && (decl.Parent < 0 || source.Declarations[decl.Parent].Kind != "interface") {
		return ir.Type{}, nil
	}
	return v.memberType(m.BindingTarget, use.Receiver, ir.ComputedType, ir.SourceLocation{}, read)
}

func (v *valueResolver) callbackResult(f ir.Facts, at ir.Span, read inference.ReadType) (ir.Type, error) {
	if f.Values.Values[at].Op != 0 {
		t, err := v.operandSignature(f, at, read)
		if err != nil {
			return ir.Type{}, err
		}
		return v.invoke(t, ir.SourceLocation{}, read)
	}
	return v.readType(ir.ResultKey(f.Path, at), read)
}
