package module

import (
	"github.com/compforge/codegraph/internal/analysis/inference"
	"github.com/compforge/codegraph/internal/analysis/types"
	"github.com/compforge/codegraph/internal/ir"
)

func (v *valueResolver) libraryMethod(receiver ir.Type, name string) (ir.LibraryMethod, bool) {
	if len(receiver.Layers) == 0 && !receiver.AllowsMember(name) {
		return ir.LibraryMethod{}, false
	}
	var model ir.LibraryType
	if wrappedBy(receiver, ir.ArrayLayer) {
		model = v.library.Array
	} else if len(receiver.Layers) == 0 {
		model = v.library.Types[receiver.Intrinsic]
	}
	method, ok := model.Methods[name]
	return method, ok
}

func libraryBindings(receiver ir.Type) ir.TypeMapper {
	if element := types.ArrayElement(receiver); element.Known() {
		return modelArguments(element)
	}
	return append(ir.TypeMapper{{TypeReference: receiver.TypeReference}}, receiver.Bindings...)
}

func modelArguments(args ...ir.Type) ir.TypeMapper {
	return ir.TypeMapper{{TypeReference: ir.TypeReference{Operands: args}}}
}

// +spec=Receiver parameters type the callback. Method parameters type its
// result. Explicit arguments take precedence over callback inference.
// +link=component://docs/analysis.md#库签名实例化
func (v *valueResolver) libraryResult(f ir.Facts, receiver ir.Type, call ir.ValueExpr, method ir.LibraryMethod, read inference.ReadType) (ir.Type, error) {
	result := method.Result()
	if !result.Known() {
		return ir.Type{}, nil
	}
	frames := libraryBindings(receiver)
	if len(method.InferenceConstraints) > 0 {
		if len(f.Values.Arguments[call.Application]) == 0 {
			return ir.Type{}, nil
		}
		arg, err := v.readType(ir.ExpressionKey{Path: f.Path, Span: call.Application, Role: ir.TypeArgument}, read)
		if err != nil || !arg.Known() {
			return ir.Type{}, err
		}
		if _, written := f.Values.TypeArguments[call.Application]; written {
			arg, err = v.evaluate(arg, read)
			if err != nil || !arg.Known() {
				return ir.Type{}, err
			}
		} else if method.Flatten {
			flat, err := types.FlatMapResult(arg, v.graph.Values.Charge)
			flat.Confidence = flat.Confidence.Weaker(receiver.Confidence)
			return flat, err
		}
		frames = modelArguments(arg)
	}
	t, err := v.instantiate(result, frames, read)
	t.Confidence = t.Confidence.Weaker(receiver.Confidence).Weaker(ir.Constrained)
	return t, err
}
