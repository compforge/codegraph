package module

import (
	"github.com/compforge/codegraph/internal/analysis/inference"
	"github.com/compforge/codegraph/internal/analysis/types"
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
	case ir.FallbackContext:
		t, err = v.readType(ir.ExpressionKey{Path: f.Path, Span: edge.Parent}, read)
	case ir.AssignmentContext:
		t, err = v.assignmentContext(f, edge.Parent, read)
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
			if edge.Rest {
				params, resolveErr := v.parameterList(parent, read)
				if resolveErr != nil {
					return nil, resolveErr
				}
				t, err = v.evaluation(read).ParameterSuffix(params, edge.Slot)
			} else {
				t, err = v.functionParameter(parent, edge.Slot, read)
			}
		case ir.MemberContext:
			t, err = v.memberContext(parent, edge.Member, read)
		case ir.ElementContext:
			t, err = v.projection(read).Binding(parent, edge.Slot)
		case ir.ReturnContext:
			if len(parent.Layers) == 0 {
				t, err = v.signatureResult(parent, read)
			}
		case ir.TransparentContext:
			t = parent
		}
		t.Confidence = t.Confidence.Weaker(parent.Confidence)
	}
	if err == nil {
		t, err = v.evaluate(t, read)
	}
	if err == nil && edge.Awaited {
		t, err = types.Awaited(t, v.graph.Values.Charge)
	}
	if err != nil || !t.Known() {
		return nil, err
	}
	t.Confidence = t.Confidence.Weaker(ir.Constrained)
	return ir.TypeSet{t}, nil
}

// +spec=An assignment takes its expected type from the destination contract.
// +why=Reading the stored value would depend on preceding writes or the RHS itself.
// +link=component://docs/analysis.md#上下文类型
func (v *valueResolver) assignmentContext(f ir.Facts, target ir.Span, read inference.ReadType) (ir.Type, error) {
	expr := f.Values.Values[target]
	switch expr.Op {
	case ir.ValueName:
		site := v.graph.Names[ir.SourceLocation{Path: f.Path, Span: target}].ValueSite
		if site.Path == f.Path && site.End != 0 {
			return v.readType(ir.DeclarationTypeKey(site.Path, site.Span), read)
		}
	case ir.MemberValue:
		owner, err := v.readType(ir.ExpressionKey{Path: f.Path, Span: expr.Input}, read)
		if err != nil || !owner.Known() {
			return ir.Type{}, err
		}
		t, err := v.memberContext(owner, expr.Name, read)
		t.Confidence = t.Confidence.Weaker(owner.Confidence)
		return t, err
	}
	return ir.Type{}, nil
}

func (v *valueResolver) argumentContext(f ir.Facts, edge ir.TypeContext, read inference.ReadType, member inference.ReadMember) (ir.Type, error) {
	call := f.Values.Values[edge.Parent]
	if call.Op == ir.CallResult && call.Name != "" {
		b := externalDeclaration(f, call.Name, "", call.Input, valueDeclarations)
		if b.Call != "" {
			return v.declarationArgument(b.Parameters, edge.Slot), nil
		}
	}
	callee, selected, err := v.callSignature(f, call, read, member)
	if err != nil {
		return ir.Type{}, err
	}
	if selected.BuiltinMethod {
		return v.projectLibraryCall(f, call, selected.Receiver, v.projection(read), func(c types.LibraryCall) (ir.Type, error) {
			if id := v.declarationID(c.Receiver); id != "" {
				shape := v.graph.Scope.Resolution.TypeScriptDeclarations.Types[id]
				params := shape.Parameters[call.Name]
				if edge.Slot >= 0 && edge.Slot < len(params) && params[edge.Slot].ReceiverArgument && c.Receiver.DeclarationID() != "" {
					return v.projection(read).Argument(c.Receiver, 0)
				}
				return v.declarationArgument(params, edge.Slot), nil
			}
			return c.CallbackType(edge.Slot), nil
		})
	}
	site := ir.SourceLocation{Path: f.Path, Span: call.Application}
	t, err := v.argumentContract(callee, site, edge.Slot, read)
	t.Confidence = t.Confidence.Weaker(callee.Confidence)
	return t, err
}

// +spec=For a direct parameter T inferred from this argument, contextualize
// the literal with T's bound. The argument itself still supplies the actual T.
// +why=Reading the inferred literal here would make it supply its own context.
// +link=component://docs/analysis.md#上下文类型
func (v *valueResolver) argumentContract(callee ir.Type, site ir.SourceLocation, slot int, read inference.ReadType) (ir.Type, error) {
	callee = v.atCall(callee, site)
	if len(callee.Bindings) == 0 || callee.Bindings[0].Application != site || len(v.files[site.Path].Values.TypeArguments[site.Span]) != 0 {
		return v.functionParameter(callee, slot, read)
	}
	sig, _, err := v.signature(callee.Symbol.Anchor, parameterTypes, read)
	if err != nil {
		return ir.Type{}, err
	}
	param := sig.Parameter(slot)
	if param.Parameter.Owner != callee.Bindings[0].Owner || len(param.Layers) != 0 {
		return v.functionParameter(callee, slot, read)
	}
	bound, err := v.apparentType(param, read)
	if err != nil || bound.Parameter == param.Parameter {
		return ir.Type{}, err
	}
	return v.instantiate(bound, callee.Bindings, read)
}

func (v *valueResolver) functionParameter(contract ir.Type, position int, read inference.ReadType) (ir.Type, error) {
	params, err := v.parameterList(contract, read)
	if err != nil {
		return ir.Type{}, err
	}
	return v.evaluation(read).ParameterAt(params, position)
}

func (v *valueResolver) memberContext(owner ir.Type, name string, read inference.ReadType) (ir.Type, error) {
	if len(owner.Layers) != 0 {
		return ir.Type{}, nil
	}
	// +spec=An external member contract supplies parameter types without
	// identifying the implementation or creating an external call target.
	// +link=component://docs/languages.md#声明环境
	if id := owner.DeclarationID(); id != "" && owner.AllowsMember(name) {
		shape := v.graph.Scope.Resolution.TypeScriptDeclarations.Types[id]
		if params := shape.Parameters[name]; len(params) != 0 {
			if err := v.graph.Values.Charge(len(params)); err != nil {
				return ir.Type{}, err
			}
			inputs := make([]ir.Type, len(params))
			for i := range params {
				inputs[i] = v.declarationArgument(params, i)
			}
			return ir.Type{Intrinsic: ir.Callback, TypeReference: ir.TypeReference{Operands: inputs}, Confidence: ir.Constrained}, nil
		}
		if _, _, field := v.libraryMember(owner, name); field != nil {
			return v.instantiate(*field, types.LibraryBindings(owner), read)
		}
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
	// A generic method keeps its own parameters symbolic. The receiver
	// can still bind outer parameters and the method can supply bounds.
	if source.Values == nil {
		return ir.Type{}, nil
	}
	if use.Receiver.Structural.Path == "" && (decl.Parent < 0 || source.Declarations[decl.Parent].Kind != "interface") {
		return ir.Type{}, nil
	}
	return v.memberType(m.BindingTarget, use.Receiver, ir.ComputedType, ir.SourceLocation{}, read)
}

func (v *valueResolver) declarationArgument(params []pkg.DeclarationParameter, slot int) ir.Type {
	if slot < 0 || slot >= len(params) {
		return ir.Type{}
	}
	t := v.library.DeclarationType(params[slot].Type)
	t.Nullable = t.Nullable || params[slot].Nullable && t.Known()
	return t
}
