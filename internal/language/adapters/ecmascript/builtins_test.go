package ecmascript

import (
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

func TestStandardInstances(t *testing.T) {
	for _, name := range []string{"Uint8Array", "Float64Array", "BigInt64Array"} {
		kind := standardInstance(name)
		model := library.Types[kind]
		if result := model.Methods["subarray"].Results; kind == "" || len(result) != 1 || result[0].Intrinsic != kind || result[0].Confidence != ir.Constrained {
			t.Errorf("%s.subarray yielded %+v", name, result)
		}
		if method, ok := model.Methods["reduce"]; !ok || len(method.Results) != 0 || model.Properties["buffer"] != nil {
			t.Errorf("%s has conflicting overloads and a union buffer", name)
		}
	}
	buffer := library.Types[standardInstance("DataView")].Properties["buffer"]
	if buffer == nil || buffer.Intrinsic != standardInstance("ArrayBuffer") {
		t.Errorf("DataView.buffer yielded %+v", buffer)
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
