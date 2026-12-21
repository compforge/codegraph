package ecmascript

import (
	canopy "m31labs.dev/canopy/pkg/facts"

	"github.com/compforge/codegraph/internal/analysis/types"
	"github.com/compforge/codegraph/internal/ir"
)

const (
	arrayConstructor   ir.IntrinsicType = "ecmascript.ArrayConstructor"
	setType            ir.IntrinsicType = "ecmascript.Set"
	mapType            ir.IntrinsicType = "ecmascript.Map"
	jsonValue          ir.IntrinsicType = "ecmascript.JSONValue"
	jsonObject         ir.IntrinsicType = "ecmascript.JSON"
	objectConstructor  ir.IntrinsicType = "ecmascript.ObjectConstructor"
	fulfilledResult    ir.IntrinsicType = "ecmascript.PromiseFulfilledResult"
	rejectedResult     ir.IntrinsicType = "ecmascript.PromiseRejectedResult"
	promiseConstructor ir.IntrinsicType = "ecmascript.PromiseConstructor"
)

var library = standardLibrary()

func standardLibrary() ir.Library {
	lib := collectionLibrary()
	lib.Applications = map[string]ir.IntrinsicType{
		"Map": mapType, "ReadonlyMap": mapType,
		"Set": setType, "ReadonlySet": setType,
	}
	addStandardMembers(lib)
	return lib
}

// A written application supplies its own slots. Otherwise the constructor
// takes a single synchronous iterable, with tuple context only for entries.
func (r *typeReader) recordCollectionConstruction(kind ir.IntrinsicType, site Span, args []canopy.CallArgumentFact, contexts map[Span]literalContext) {
	flow := r.f.Values
	params, written := flow.TypeArguments[site]
	if written && len(params) != len(library.Types[kind].Constructor) || !written && (len(args) != 1 || args[0].Spread) {
		return
	}
	flow.Values[site] = ir.ValueExpr{Op: ir.IntrinsicValue, Intrinsic: kind, Application: site}
	if !written {
		r.recordArguments(site, args)
		if inputs := flow.Arguments[site]; kind == mapType && len(inputs) == 1 {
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
	iteration := ir.InferenceConstraint{Path: []ir.TypeProjection{{Iteration: ir.SyncIteration}}}
	from := generic(method(array, element, number), iteration)
	from.Callback.Argument = 1
	from.Callback.Transform = ir.MapElements
	values := ir.InferenceConstraint{Path: []ir.TypeProjection{{Index: true}}}
	promise := param(0)
	promise.Layers = []ir.TypeLayer{ir.PromiseLayer}
	all := generic(method(promise), ir.InferenceConstraint{Argument: 0})
	all.InferredArity = 1
	all.Collect = ir.SyncIteration | ir.AwaitYield
	// +spec=The settled result wraps each awaited element, preserving the
	// distinction between a successful payload and an opaque rejection.
	// +link=component://docs/languages.md#标准库类型模型
	fulfilled := ir.Type{Intrinsic: fulfilledResult, TypeReference: ir.TypeReference{Operands: []ir.Type{element}}, Confidence: ir.Constrained}
	rejected := ir.Type{Intrinsic: rejectedResult, Confidence: ir.Constrained}
	settled := types.Compose(ir.Union, []ir.Type{fulfilled, rejected})
	allSettled := all
	allSettled.CollectedElement = &settled
	status := func(value string) *ir.Type {
		return &ir.Type{Intrinsic: ir.String, Literal: &ir.Literal{Kind: "string", Value: value}, Confidence: ir.Constrained}
	}
	// +spec=Resolution adopts a value, fulfillment adopts the callback
	// result, and cleanup preserves the original payload. A second handler
	// introduces another result source outside the single-handler rule.
	// +link=component://docs/languages.md#标准库类型模型
	await := ir.TypeProjection{Await: "then"}
	resolve := generic(method(promise), ir.InferenceConstraint{Argument: 0, Path: []ir.TypeProjection{await}})
	resolve.InferredArity = 1
	then := generic(method(promise, element), ir.InferenceConstraint{Argument: 0, Path: []ir.TypeProjection{{Signature: ir.ReturnType}, await}})
	then.InferredArity = 1
	// +spec=A reviver can replace any subtree with a repository value.
	// Only a single positional input proves a plain decoded result.
	// +link=component://docs/languages.md#标准库类型模型
	data := ir.Type{Intrinsic: jsonValue, Nullable: true, Confidence: ir.Constrained}
	parse := method(data)
	parse.InferredArity = 1
	layers := map[ir.TypeLayer]ir.LibraryType{
		ir.ArrayLayer:   {Methods: arrays},
		ir.PromiseLayer: {Methods: map[string]ir.LibraryMethod{"then": then, "finally": method(promise)}},
	}
	return ir.Library{Layers: layers, Types: map[ir.IntrinsicType]ir.LibraryType{
		jsonValue:        {Dynamic: true, Index: &ir.LibraryIndex{Keys: []ir.IntrinsicType{ir.String, ir.Number}, Value: data}},
		jsonObject:       {Methods: map[string]ir.LibraryMethod{"parse": parse}},
		arrayConstructor: {Methods: map[string]ir.LibraryMethod{"from": from}},
		setType: {Constructor: ir.SlotConstraints{0: {iteration}}, Iteration: element, Methods: map[string]ir.LibraryMethod{
			"keys":    method(types.IterableOf(element)),
			"values":  method(types.IterableOf(element)),
			"entries": method(types.IterableOf(types.TupleOf(element, element))),
			"forEach": method(ir.Type{}, element, element),
		}},
		promiseConstructor: {Methods: map[string]ir.LibraryMethod{"all": all, "allSettled": allSettled, "resolve": resolve}},
		fulfilledResult:    {Closed: true, Properties: map[string]*ir.Type{"status": status("fulfilled"), "value": &element}},
		rejectedResult:     {Closed: true, Properties: map[string]*ir.Type{"status": status("rejected"), "reason": {Intrinsic: ir.Unknown, Confidence: ir.Constrained}}},
		mapType: {Constructor: entries, Iteration: entry, Methods: map[string]ir.LibraryMethod{
			"get":     method(value),
			"forEach": method(ir.Type{}, value, key),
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
