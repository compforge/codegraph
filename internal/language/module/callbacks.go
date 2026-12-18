package module

import (
	"github.com/compforge/codegraph/internal/semantic"
	"github.com/compforge/codegraph/pkg"
)

// +spec=An expected type depends on the selected callee and its signature.
// It never depends on a published call edge or the callback's own result.
// +link=component://docs/analysis.md#上下文类型
func (v *valueResolver) expectedType(f semantic.Facts, param semantic.ParameterContext, read semantic.ReadType, member semantic.ReadMember) (semantic.TypeSet, error) {
	source := param.Source
	var contract, receiver semantic.Type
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
		case len(targets) == 0 && call.Op == semantic.MethodResult:
			selected := selectUse(v.files, member(memberKey(f, call)), pkg.Calls)
			receiver = selected.Receiver
			if param.ArrayElement && wrappedBy(receiver, semantic.ArrayLayer) {
				t := element(receiver)
				t.Confidence = t.Confidence.Weaker(semantic.Constrained)
				return semantic.TypeSet{t}, nil
			}
			if len(selected.Parts) != 0 || len(selected.Members) != 1 {
				return nil, nil
			}
			target = selected.Members[0].BindingTarget
		default:
			return nil, nil
		}
		binding := semantic.ArgumentBinding{Site: semantic.SourceLocation{Path: f.Path, Span: source.Call}, Callee: target.Ref, Slot: source.Slot}
		contract = binding.Parameter(v.graph)
		contract.Confidence = contract.Confidence.Weaker(target.Confidence)
	}
	if err != nil || !contract.Known() || len(contract.Layers) != 0 {
		return nil, err
	}
	var t semantic.Type
	if param.Member != "" {
		t, err = v.objectParameter(contract, param, read)
	} else {
		t, err = v.functionParameter(contract, param.Position, receiver, target.Ref, read)
	}
	if err != nil || !t.Known() {
		return nil, err
	}
	t.Confidence = t.Confidence.Weaker(semantic.Constrained).Weaker(contract.Confidence)
	return semantic.TypeSet{t}, nil
}

// A function type retains its own lexical scope through aliases. Only a
// parameter written on the selected member can refer to its receiver's T.
func (v *valueResolver) functionParameter(contract semantic.Type, position int, receiver semantic.Type, method Ref, read semantic.ReadType) (semantic.Type, error) {
	site := contract.Structural
	if site.Path == "" || len(contract.Layers) != 0 {
		return semantic.Type{}, nil
	}
	f := v.files[site.Path]
	params := f.Values.Parameters[site.Span]
	if position >= len(params) {
		return semantic.Type{}, nil
	}
	expr := params[position]
	t, err := v.declared(f, expr, read)
	if err == nil && !t.Known() && receiver.Symbol.Anchor.IsDeclaration() && method.Path == site.Path {
		d := f.Declarations[method.Declaration]
		if d.Start <= site.Start && site.End <= d.End {
			return v.memberArgument(receiver, method, expr, read)
		}
	}
	return t, err
}

func (v *valueResolver) objectParameter(owner semantic.Type, param semantic.ParameterContext, read semantic.ReadType) (semantic.Type, error) {
	matches, err := v.lookupMembers(owner, param.Member)
	if err != nil || len(matches) != 1 || matches[0].Inherited {
		return semantic.Type{}, err
	}
	m := matches[0]
	source := v.files[m.Path]
	decl := source.Declarations[m.Declaration]
	if source.Values == nil || decl.Method != nil && len(decl.Method.TypeParameters) > 0 {
		return semantic.Type{}, nil
	}
	if owner.Structural.Path == "" && (decl.Parent < 0 || source.Declarations[decl.Parent].Kind != "interface") {
		return semantic.Type{}, nil
	}
	if decl.Kind == "property" {
		types := read(semantic.DeclarationTypeKey(m.Path, decl.NameSpan))
		if len(types) != 1 {
			return semantic.Type{}, nil
		}
		return v.functionParameter(types[0], param.Position, owner, m.Ref, read)
	}
	params := v.graph.Signatures[m.Ref].Parameters
	if param.Position >= len(params) {
		return semantic.Type{}, nil
	}
	t := params[param.Position]
	if !t.Known() && owner.Symbol.Anchor.IsDeclaration() {
		expr := source.Values.Parameters[decl.NameSpan][param.Position]
		return v.memberArgument(owner, m.Ref, expr, read)
	}
	return t, nil
}
