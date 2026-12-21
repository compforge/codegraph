package module

import (
	"github.com/compforge/codegraph/internal/analysis/types"
	"github.com/compforge/codegraph/internal/ir"
)

// A callback or a model slot can depend on the array element even when
// the return value alone has a fixed primitive type.
func (v *valueResolver) fixedArrayMember(name string) bool {
	model := v.library.Layers[ir.ArrayLayer]
	if property := model.Properties[name]; property != nil {
		return property.Intrinsic != ""
	}
	method := model.Methods[name]
	return method.Result().Intrinsic != "" && len(method.Callback.Parameters) == 0
}

func (v *valueResolver) libraryMember(receiver ir.Type, name string) (ir.LibraryMethod, bool, *ir.Type) {
	var model ir.LibraryType
	switch {
	case len(receiver.Layers) > 0:
		model = v.library.Layers[receiver.Layers[0]]
	case !receiver.AllowsMember(name):
		return ir.LibraryMethod{}, false, nil
	case len(receiver.Filters) == 0 && (receiver.Intrinsic == ir.Tuple || receiver.Intrinsic == ir.EmptyArray):
		model = v.library.Layers[ir.ArrayLayer]
	case v.declarationID(receiver) != "":
		shape := v.graph.Scope.Resolution.TypeScriptDeclarations.Types[v.declarationID(receiver)]
		if ref, ok := shape.Methods[name]; ok {
			method := ir.LibraryMethod{}
			if t := declarationType(ref); t.Known() {
				method.Results = []ir.Type{t}
			}
			return method, true, nil
		}
		if ref, ok := shape.Properties[name]; ok {
			field := declarationType(ref)
			return ir.LibraryMethod{}, false, &field
		}
		// +spec=An optional property identifies its declaration even when
		// the read has no usable type. A known result can still be absent.
		// +link=component://docs/languages.md#声明环境
		if ref, ok := shape.OptionalProperties[name]; ok {
			field := declarationType(ref)
			field.Nullable = field.Known()
			// An optional callback has an external call origin when invoked.
			// Its presence and return type are still unknown.
			_, callable := shape.Parameters[name]
			return ir.LibraryMethod{}, callable, &field
		}
	default:
		model = v.library.Types[receiver.Intrinsic]
	}
	method, ok := model.Methods[name]
	return method, ok, model.Properties[name]
}

// +spec=Keep each library receiver with its own type arguments until
// every branch supplies the requested result, argument or callback type.
// +link=component://docs/analysis.md#库签名实例化
func (v *valueResolver) projectLibraryCall(f ir.Facts, call ir.ValueExpr, receiver ir.Type, p types.Projection, project func(types.LibraryCall) (ir.Type, error)) (ir.Type, error) {
	return p.Distribute(receiver, func(part ir.Type) (ir.Type, error) {
		method, ok, _ := v.libraryMember(part, call.Name)
		if !ok {
			return ir.Type{}, nil
		}
		return project(libraryCall(f, part, call, method))
	})
}

func libraryCall(f ir.Facts, receiver ir.Type, call ir.ValueExpr, method ir.LibraryMethod) types.LibraryCall {
	_, written := f.Values.TypeArguments[call.Application]
	return types.LibraryCall{
		Method:           method,
		Receiver:         receiver,
		Site:             ir.SourceLocation{Path: f.Path, Span: call.Application},
		Arguments:        f.Values.Arguments[call.Application],
		IntegerArguments: f.Values.IntegerArguments,
		Spread:           call.Spread,
		Explicit:         written,
	}
}

// Only a direct callback or a single value binding can supply the test.
// Interpret its target in the predicate declaration's lexical scope.
func (v *valueResolver) predicate(site ir.SourceLocation) (ir.Facts, ir.TypePredicate, bool) {
	f, at := v.files[site.Path], site.Span
	binding := v.graph.Callables[site]
	if binding.SourceCount() == 1 && len(binding.Targets) == 1 && binding.Targets[0].IsDeclaration() {
		ref := binding.Targets[0]
		f = v.files[ref.Path]
		at = f.Declarations[ref.Declaration].NameSpan
	}
	if f.Values == nil {
		return f, ir.TypePredicate{}, false
	}
	predicate, ok := f.Values.Predicates[at]
	return f, predicate, ok
}

func (v *valueResolver) predicateType(site ir.SourceLocation, parameter int) (ir.Type, error) {
	f, predicate, ok := v.predicate(site)
	if !ok || predicate.Kind != ir.TypeTest || predicate.Parameter != parameter {
		return ir.Type{}, nil
	}
	return v.assertedType(f, predicate)
}

func (v *valueResolver) assertedType(f ir.Facts, predicate ir.TypePredicate) (ir.Type, error) {
	// Read immutable annotations only. An unsupported target leaves the
	// original element intact, independently of the solver's visit order.
	target, err := v.annotation(f, predicate.Type, v.writtenType)
	if err != nil || !target.Known() {
		return ir.Type{}, err
	}
	// A deferred predicate is usable only after its operands resolve.
	// Keep the original element when the written evidence is incomplete.
	var readErr error
	resolved, err := v.evaluate(target, func(key ir.ExpressionKey) ir.TypeSet {
		if readErr != nil {
			return nil
		}
		t, err := v.writtenType(key)
		if err != nil || !t.Known() {
			readErr = err
			return nil
		}
		return ir.TypeSet{t}
	})
	if readErr != nil {
		return ir.Type{}, readErr
	}
	return resolved, err
}
