package ecmascript

import (
	"github.com/compforge/codegraph/internal/analysis/types"
	"github.com/compforge/codegraph/internal/ir"
)

const (
	mapType           ir.IntrinsicType = "ecmascript.Map"
	objectConstructor ir.IntrinsicType = "ecmascript.ObjectConstructor"
)

var library = collectionLibrary()

func Library() ir.Library { return library }

// +spec=Only a proven receiver selects a library signature. No library
// symbol is published, even if a result leads to a repository declaration.
// +link=component://docs/languages.md#标准库类型模型
func collectionLibrary() ir.Library {
	param := func(slot int) ir.Type {
		return ir.Type{Parameter: ir.TypeParameter{Model: true, Slot: slot}, Confidence: ir.Constrained}
	}
	method := func(result ir.Type, callback ...ir.Type) ir.LibraryMethod {
		m := ir.LibraryMethod{Callback: ir.Signature{Parameters: callback}}
		if result.Known() {
			m.Results = []ir.Type{result}
		}
		return m
	}
	generic := func(m ir.LibraryMethod, constraint ir.InferenceConstraint) ir.LibraryMethod {
		m.InferenceConstraints = map[int][]ir.InferenceConstraint{0: {constraint}}
		return m
	}
	number := ir.Type{Intrinsic: ir.Number, Confidence: ir.Constrained}
	text := ir.Type{Intrinsic: ir.String, Confidence: ir.Constrained}
	element := param(0)
	array := types.ArrayOf(element)
	mapping := generic(method(types.ArrayOf(param(0)), element, number, array), ir.InferenceConstraint{CallbackResult: true})
	flatten := mapping
	flatten.Flatten = true
	arrays := map[string]ir.LibraryMethod{
		"map":     mapping,
		"flatMap": flatten,
		"filter":  method(array, element, number, array),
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
		arrays[name] = method(element, element, number, array)
	}
	for _, name := range []string{"at", "pop", "shift"} {
		arrays[name] = method(element)
	}
	for _, name := range []string{"findIndex", "findLastIndex", "every", "some", "forEach"} {
		arrays[name] = method(ir.Type{}, element, number, array)
	}
	for _, name := range []string{"reduce", "reduceRight"} {
		arrays[name] = method(ir.Type{}, ir.Type{}, element, number, array)
	}
	key, value := param(0), param(1)
	entry := types.TupleOf(key, value)
	values := ir.InferenceConstraint{Path: []ir.TypeProjection{{Index: true}}}
	return ir.Library{Array: ir.LibraryType{Methods: arrays}, Types: map[ir.IntrinsicType]ir.LibraryType{
		mapType: {Iteration: entry, Methods: map[string]ir.LibraryMethod{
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
