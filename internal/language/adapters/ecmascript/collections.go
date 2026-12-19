package ecmascript

import (
	canopy "m31labs.dev/canopy/pkg/facts"

	"github.com/compforge/codegraph/internal/analysis/types"
	"github.com/compforge/codegraph/internal/ir"
)

const (
	mapType            ir.IntrinsicType = "ecmascript.Map"
	objectConstructor  ir.IntrinsicType = "ecmascript.ObjectConstructor"
	promiseConstructor ir.IntrinsicType = "ecmascript.PromiseConstructor"
)

var library = collectionLibrary()

func Library() ir.Library { return library }

// The entries overload takes one synchronous iterable. An explicit list
// determines both slots without consulting the input.
func (r *typeReader) recordMapConstruction(site Span, args []canopy.CallArgumentFact, contexts map[Span]literalContext) {
	flow := r.f.Values
	params, written := flow.TypeArguments[site]
	if written && len(params) != 2 || !written && (len(args) != 1 || args[0].Spread) {
		return
	}
	flow.Values[site] = ir.ValueExpr{Op: ir.IntrinsicValue, Intrinsic: mapType, Application: site}
	if !written {
		r.recordArguments(site, args)
		if inputs := flow.Arguments[site]; len(inputs) == 1 {
			contexts[inputs[0]] = entriesContext
		}
	}
}

// +spec=Only a proven receiver selects a library signature. No library
// symbol is published, even if a result leads to a repository declaration.
// +link=component://docs/languages.md#标准库类型模型
func collectionLibrary() ir.Library {
	param := func(slot int) ir.Type {
		return ir.Type{Parameter: ir.TypeParameter{Model: true, Slot: slot}, Confidence: ir.Constrained}
	}
	method := func(result ir.Type, callback ...ir.Type) ir.LibraryMethod {
		m := ir.LibraryMethod{Callback: ir.LibraryCallback{Argument: 0, Parameters: callback}}
		if result.Known() {
			m.Results = []ir.Type{result}
		}
		return m
	}
	generic := func(m ir.LibraryMethod, constraint ir.InferenceConstraint) ir.LibraryMethod {
		m.InferenceConstraints = ir.SlotConstraints{0: {constraint}}
		return m
	}
	number := ir.Type{Intrinsic: ir.Number, Confidence: ir.Constrained}
	text := ir.Type{Intrinsic: ir.String, Confidence: ir.Constrained}
	element := param(0)
	array := types.ArrayOf(element)
	mapping := method(types.ArrayOf(param(0)), element, number, array)
	mapping.Callback.Transform = ir.MapElements
	flatMap := mapping
	flatMap.Flatten = true
	flat := method(array)
	flat.Flatten = true
	filter := method(array, element, number, array)
	filter.Callback.Transform = ir.RefineElement
	filter.Callback.ElementParameter = 0
	arrays := map[string]ir.LibraryMethod{
		"map":     mapping,
		"flatMap": flatMap,
		"flat":    flat,
		"filter":  filter,
		"entries": method(types.IterableOf(types.TupleOf(number, element))),
		"keys":    method(types.IterableOf(number)),
		"values":  method(types.IterableOf(element)),
	}
	for _, name := range []string{"slice", "reverse", "toReversed"} {
		arrays[name] = method(array)
	}
	for _, name := range []string{"sort", "toSorted"} {
		arrays[name] = method(array, element, element)
	}
	for _, name := range []string{"find", "findLast"} {
		find := method(element)
		find.Callback = filter.Callback
		arrays[name] = find
	}
	for _, name := range []string{"at", "pop", "shift"} {
		arrays[name] = method(element)
	}
	for _, name := range []string{"findIndex", "findLastIndex", "every", "some", "forEach"} {
		arrays[name] = method(ir.Type{}, element, number, array)
	}
	for _, name := range []string{"reduce", "reduceRight"} {
		fold := method(param(0), ir.Type{}, element, number, array)
		fold.Callback.State = &ir.IterationState{InitialArgument: 1, Parameter: 0, WhenOmitted: ir.SyncIteration}
		arrays[name] = fold
	}
	key, value := param(0), param(1)
	entry := types.TupleOf(key, value)
	// new Map<K, V>(entries: Iterable<readonly [K, V]>)
	entries := ir.SlotConstraints{}
	for slot := range 2 {
		entries[slot] = []ir.InferenceConstraint{{Path: []ir.TypeProjection{
			{Iteration: ir.SyncIteration}, {Intrinsic: ir.Tuple, Width: 2, Slot: slot},
		}}}
	}
	values := ir.InferenceConstraint{Path: []ir.TypeProjection{{Index: true}}}
	collection := param(0)
	collection.Layers = []ir.TypeLayer{ir.PromiseLayer}
	all := generic(method(collection), ir.InferenceConstraint{Argument: 0})
	all.Collect = ir.SyncIteration | ir.AwaitYield
	return ir.Library{Array: ir.LibraryType{Methods: arrays}, Types: map[ir.IntrinsicType]ir.LibraryType{
		promiseConstructor: {Methods: map[string]ir.LibraryMethod{"all": all}},
		mapType: {Constructor: entries, Iteration: entry, Methods: map[string]ir.LibraryMethod{
			"get":     method(value),
			"keys":    method(types.IterableOf(key)),
			"values":  method(types.IterableOf(value)),
			"entries": method(types.IterableOf(entry)),
		}},
		objectConstructor: {Methods: map[string]ir.LibraryMethod{
			"values":  generic(method(types.ArrayOf(param(0))), values),
			"entries": generic(method(types.ArrayOf(types.TupleOf(text, param(0)))), values),
			"keys":    generic(method(types.ArrayOf(text)), values),
		}},
	}}
}
