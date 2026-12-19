package module

import (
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

// +spec=Keep each library receiver with its own type arguments until
// every branch supplies the requested result, argument or callback type.
// +link=component://docs/analysis.md#库签名实例化
func (v *valueResolver) projectLibraryCall(f ir.Facts, call ir.ValueExpr, receiver ir.Type, p types.Projection, project func(types.LibraryCall) (ir.Type, error)) (ir.Type, error) {
	return p.Distribute(receiver, func(part ir.Type) (ir.Type, error) {
		method, ok := v.libraryMethod(part, call.Name)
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
func (v *valueResolver) predicateType(site ir.SourceLocation, parameter int) (ir.Type, error) {
	f, at := v.files[site.Path], site.Span
	binding := v.graph.Callables[site]
	if binding.SourceCount() == 1 && len(binding.Targets) == 1 && binding.Targets[0].IsDeclaration() {
		ref := binding.Targets[0]
		f = v.files[ref.Path]
		at = f.Declarations[ref.Declaration].NameSpan
	}
	if f.Values == nil {
		return ir.Type{}, nil
	}
	predicate, ok := f.Values.Predicates[at]
	if !ok || predicate.Parameter != parameter {
		return ir.Type{}, nil
	}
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
