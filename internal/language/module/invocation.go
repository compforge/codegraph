package module

import (
	"github.com/compforge/codegraph/internal/analysis/inference"
	"github.com/compforge/codegraph/internal/analysis/types"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// A method value closes over the receiver's type arguments. Its own
// generic parameters remain free until a particular invocation.
func (v *valueResolver) functionType(target bindingTarget, frames ir.TypeMapper) ir.Type {
	// A literal's declaration identifies the call target, while its signature
	// and inferred return belong to the whole expression, not the arrow token.
	owner := v.files[target.Path]
	if owner.Values != nil && len(owner.Values.FunctionLiterals) != 0 {
		span := owner.Declarations[target.Declaration].Span
		if i, ok := owner.Values.FunctionLiterals[span]; ok && i == target.Declaration && owner.Values.Values[span].Op == ir.FunctionType {
			return ir.Type{Structural: ir.ExpressionKey{Path: target.Path, Span: span}, Bindings: frames, Confidence: target.Confidence}
		}
	}
	return ir.Type{
		Symbol:     v.namespaces.SymbolOf(target.Ref).ID,
		Bindings:   frames,
		Confidence: target.Confidence,
	}
}

func (v *valueResolver) operandSignature(f ir.Facts, at ir.Span, read inference.ReadType) (ir.Type, error) {
	binding := v.graph.Callables[ir.SourceLocation{Path: f.Path, Span: at}]
	count := binding.SourceCount()
	if count == 0 {
		t, err := v.readType(ir.ExpressionKey{Path: f.Path, Span: at}, read)
		t.Confidence = t.Confidence.Weaker(ir.Constrained)
		return t, err
	}
	if count == 1 && len(binding.Targets) == 1 {
		return v.functionType(binding.Targets[0], nil), nil
	}
	if err := v.graph.Values.Charge(count); err != nil {
		return ir.Type{}, err
	}
	parts := make([]ir.Type, 0, count)
	for _, target := range binding.Targets {
		parts = append(parts, v.functionType(target, nil))
	}
	for _, source := range binding.Operands {
		t, err := v.readType(ir.ExpressionKey{Path: source.Path, Span: source.Span}, read)
		if err != nil {
			return ir.Type{}, err
		}
		parts = append(parts, t)
	}
	return types.Join(parts), nil
}

// +spec=Argument inference, callback context and result inference consume
// the same signature source. Only value bindings can prove call edges.
// +link=component://docs/analysis.md#函数值绑定
func (v *valueResolver) callSignature(f ir.Facts, call ir.ValueExpr, read inference.ReadType, member inference.ReadMember) (ir.Type, ir.Selection, error) {
	var t ir.Type
	var selected ir.Selection
	var err error
	switch call.Op {
	case ir.ConstructedType:
		instance, err := v.declared(f, call, read)
		class := instance.Symbol.Anchor
		if err != nil || !class.IsDeclaration() {
			return ir.Type{}, ir.Selection{}, err
		}
		owner := v.files[class.Path]
		if owner.Values != nil {
			if i, ok := owner.Values.Constructors[owner.Declarations[class.Declaration].NameSpan]; ok {
				ctor := ir.DeclarationRef(class.Path, i)
				t = v.functionType(bindingTarget{Ref: ctor, Confidence: instance.Confidence}, v.callBindings(class, instance.Application))
			}
		}
	case ir.CallResult:
		t, err = v.operandSignature(f, call.Input, read)
	case ir.MethodResult:
		// A namespace-qualified function uses its import binding.
		if _, bound := v.graph.Callables[ir.SourceLocation{Path: f.Path, Span: call.Selector}]; bound {
			t, err = v.operandSignature(f, call.Selector, read)
			break
		}
		selected = member(v.memberKey(f, call))
		receiver := selected.Receiver
		if selected.BuiltinMethod && receiver.Intrinsic == ir.Tuple && len(receiver.Layers) == 0 && !v.fixedArrayMember(call.Name) {
			element, err := v.projection(read).Yield(receiver, ir.SyncIteration)
			if err != nil || !element.Known() {
				return ir.Type{}, ir.Selection{}, err
			}
			selected.Receiver = types.ArrayOf(element)
		}
		if selected.BuiltinMethod || selected.Writes == nil && receiver.Compound != nil && receiver.Compound.Kind == ir.Intersection {
			break
		}
		t, err = v.memberResult(selectUse(v.files, selected, pkg.Reads), ir.MemberValue, ir.SourceLocation{}, read)
		if err == nil {
			t, err = v.evaluate(t, read)
			t.Confidence = t.Confidence.Weaker(ir.Constrained)
		}
	}
	return t, selected, err
}

// A call supplies the innermost substitution for each selected signature.
// Receiver bindings stay local to the branch that supplied them.
func (v *valueResolver) atCall(t ir.Type, site ir.SourceLocation) ir.Type {
	if ref := t.Symbol.Anchor; ref.IsDeclaration() && site.End != 0 {
		t.Bindings = append(v.callBindings(ref, site), t.Bindings...)
	}
	return t
}

func (v *valueResolver) callResult(f ir.Facts, call ir.ValueExpr, read inference.ReadType, member inference.ReadMember) (ir.Type, error) {
	if call.Op == ir.CallResult && call.Name != "" {
		b := externalDeclaration(f, call.Name, "", call.Input, valueDeclarations)
		if b.Call != "" {
			result, err := v.declarationResult(f, call, ir.Type{}, b.Call, b.Overloads, read)
			// The wrapper identity is stable before its member signature is known.
			if _, explicit := f.Values.TypeArguments[call.Application]; b.IndexedResult && !explicit && !call.Spread {
				result.Application = ir.SourceLocation{Path: f.Path, Span: call.Application}
			}
			return result, err
		}
	}
	t, selected, err := v.callSignature(f, call, read, member)
	if err != nil {
		return ir.Type{}, err
	}
	if selected.BuiltinMethod {
		evaluation := v.evaluation(read)
		return v.projectLibraryCall(f, call, selected.Receiver, evaluation.Projection, func(c types.LibraryCall) (ir.Type, error) {
			if id := v.declarationID(c.Receiver); id != "" && !c.Method.Result().Parameter.Model {
				shape := v.graph.Scope.Resolution.TypeScriptDeclarations.Types[id]
				return v.declarationResult(f, call, c.Receiver, shape.Methods[call.Name], shape.Overloads[call.Name], read)
			}
			return c.Result(evaluation, v.predicateType)
		})
	}
	if receiver := selected.Receiver; selected.Writes == nil && receiver.Compound != nil && receiver.Compound.Kind == ir.Intersection {
		methods := selectUse(v.files, selected, pkg.Calls)
		return v.memberResult(methods, call.Op, ir.SourceLocation{Path: f.Path, Span: call.Application}, read)
	}
	return v.invoke(t, ir.SourceLocation{Path: f.Path, Span: call.Application}, read)
}

func (v *valueResolver) invoke(t ir.Type, site ir.SourceLocation, read inference.ReadType) (ir.Type, error) {
	if len(t.Layers) != 0 || len(t.Filters) != 0 {
		return ir.Type{}, nil
	}
	if t.Compound != nil && t.Compound.Kind == ir.Union {
		if err := v.graph.Values.Charge(len(t.Compound.Parts)); err != nil {
			return ir.Type{}, err
		}
		parts := make([]ir.Type, 0, len(t.Compound.Parts))
		for _, signature := range t.Compound.Parts {
			result, err := v.invoke(signature, site, read)
			if err != nil {
				return ir.Type{}, err
			}
			parts = append(parts, result)
		}
		return types.Join(parts), nil
	}
	result, err := v.signatureResult(v.atCall(t, site), read)
	result.Confidence = result.Confidence.Weaker(t.Confidence)
	return result, err
}
