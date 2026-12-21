package ecmascript

import (
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=SDK type parameters default to a union of buffer types. No single
// backing store is assumed for an uninstantiated view.
// +link=component://docs/languages.md#标准库类型模型
func TestStandardInstances(t *testing.T) {
	library := standard().library
	for _, name := range []string{"Uint8Array", "Float64Array", "BigInt64Array"} {
		kind := standardInstance(name)
		model := library.Types[kind]
		if result := model.Methods["subarray"].Results; kind == "" || len(result) != 1 || result[0].Intrinsic != kind || result[0].Confidence != ir.Constrained {
			t.Errorf("%s.subarray yielded %+v", name, result)
		}
		if method, ok := model.Methods["reduce"]; !ok || len(method.Results) != 0 {
			t.Errorf("%s must retain reduce without a fixed overload result", name)
		}
	}
	for _, name := range []string{"DataView", "Uint8Array", "Float64Array", "BigInt64Array"} {
		buffer := library.Types[standardInstance(name)].Properties["buffer"]
		if buffer == nil || buffer.Compound == nil || buffer.Compound.Kind != ir.Union || len(buffer.Compound.Parts) != 2 {
			t.Fatalf("%s.buffer: expected the SDK buffer union, got %+v", name, buffer)
		}
		for _, want := range []string{"ArrayBuffer", "SharedArrayBuffer"} {
			if !slices.ContainsFunc(buffer.Compound.Parts, func(part ir.Type) bool { return part.Intrinsic == standardInstance(want) && part.Intrinsic != "" }) {
				t.Errorf("%s.buffer is missing %s", name, want)
			}
		}
	}
	sub := standardInstance("TypeError")
	if sub == "" || sub == standardInstance("Error") || library.Types[sub].Properties["message"] == nil {
		t.Errorf("expected distinct TypeError with inherited members, got %q", sub)
	}
	for _, name := range []string{"Array", "Promise", "Map", "Set", "String", "WeakMap", "Proxy", "JSON", "ArrayBufferLike", "HTMLElement"} {
		if kind := standardInstance(name); kind != "" {
			t.Errorf("unexpected nominal instance for %s: %q", name, kind)
		}
	}
}
