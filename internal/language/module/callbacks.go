package module

import (
	"github.com/compforge/codegraph/internal/analysis/inference"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +spec=An expected type depends on the selected callee and its signature.
// It never depends on a published call edge or the callback's own result.
// +link=component://docs/analysis.md#上下文类型
func (v *valueResolver) expectedType(f ir.Facts, param ir.ParameterContext, read inference.ReadType, member inference.ReadMember) (ir.TypeSet, error) {
	source := param.Source
	var contract, receiver ir.Type
	var target bindingTarget
	var err error
	if source.Call.End == 0 {
		contract, err = v.declared(f, source.Annotation, read)
	} else {
		call := f.Values.Values[source.Call]
		targets := v.directCallees(f, call)
		switch {
		case len(targets) == 1:
			target = targets[0]
		case len(targets) == 0 && call.Op == ir.MethodResult:
			selected := selectUse(v.files, member(memberKey(f, call)), pkg.Calls)
			receiver = selected.Receiver
			if param.ArrayElement && wrappedBy(receiver, ir.ArrayLayer) {
				t := element(receiver)
				t.Confidence = t.Confidence.Weaker(ir.Constrained)
				return ir.TypeSet{t}, nil
			}
			if len(selected.Parts) != 0 || len(selected.Members) != 1 {
				return nil, nil
			}
			target = selected.Members[0].BindingTarget
		default:
			return nil, nil
		}
		binding := ir.ArgumentBinding{Site: ir.SourceLocation{Path: f.Path, Span: source.Call}, Callee: target.Ref, Slot: source.Slot}
		contract, err = v.instantiate(binding.Parameter(v.graph), v.bindings(receiver, target.Ref, ir.SourceLocation{Path: f.Path, Span: call.Application}), read)
		contract.Confidence = contract.Confidence.Weaker(target.Confidence)
	}
	if err != nil || !contract.Known() || len(contract.Layers) != 0 {
		return nil, err
	}
	var t ir.Type
	if param.Member != "" {
		t, err = v.objectParameter(contract, param, read)
	} else {
		t, err = v.functionParameter(contract, param.Position, read)
	}
	if err != nil || !t.Known() {
		return nil, err
	}
	t.Confidence = t.Confidence.Weaker(ir.Constrained).Weaker(contract.Confidence)
	return ir.TypeSet{t}, nil
}

func (v *valueResolver) functionParameter(contract ir.Type, position int, read inference.ReadType) (ir.Type, error) {
	site := contract.Structural
	if site.Path == "" || len(contract.Layers) != 0 {
		return ir.Type{}, nil
	}
	f := v.files[site.Path]
	params := f.Values.Parameters[site.Span]
	if position >= len(params) {
		return ir.Type{}, nil
	}
	expr := params[position]
	t, err := v.declared(f, expr, read)
	if err != nil {
		return ir.Type{}, err
	}
	return v.instantiate(t, contract.Bindings, read)
}

func (v *valueResolver) objectParameter(owner ir.Type, param ir.ParameterContext, read inference.ReadType) (ir.Type, error) {
	matches, err := v.lookupMembers(owner, param.Member)
	if err != nil || len(matches) != 1 || matches[0].Inherited {
		return ir.Type{}, err
	}
	m := matches[0]
	source := v.files[m.Path]
	decl := source.Declarations[m.Declaration]
	if source.Values == nil || decl.Method != nil && len(decl.Method.TypeParameters) > 0 {
		return ir.Type{}, nil
	}
	if owner.Structural.Path == "" && (decl.Parent < 0 || source.Declarations[decl.Parent].Kind != "interface") {
		return ir.Type{}, nil
	}
	if decl.Kind == "property" {
		types := read(ir.DeclarationTypeKey(m.Path, decl.NameSpan))
		if len(types) != 1 {
			return ir.Type{}, nil
		}
		contract, err := v.instantiate(types[0], v.bindings(owner, m.Ref, ir.SourceLocation{}), read)
		if err != nil {
			return ir.Type{}, err
		}
		return v.functionParameter(contract, param.Position, read)
	}
	params := v.graph.Signatures[m.Ref].Parameters
	if param.Position >= len(params) {
		return ir.Type{}, nil
	}
	return v.instantiate(params[param.Position], v.bindings(owner, m.Ref, ir.SourceLocation{}), read)
}
