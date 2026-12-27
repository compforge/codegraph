package ecmascript

import (
	"testing"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

// +case=Only the receiver-only protocol needs a detached member inventory.
// Results and overloads of other builtins stay with the project checker.
// +link=component://docs/frontend/typescript.md#标准库类型模型
func TestStandardInstances(t *testing.T) {
	env := standard()
	for _, tc := range []struct {
		receiver, name string
		method         bool
	}{
		{"string", "trim", true}, {"number", "toFixed", true}, {"boolean", "valueOf", true},
		{"?[]", "map", true}, {"?[]", "length", false}, {"string", "length", false},
	} {
		if method, ok := env.members[tc.receiver][tc.name]; !ok || method != tc.method {
			t.Errorf("%s.%s: method=%v, present=%v", tc.receiver, tc.name, method, ok)
		}
	}
	for _, name := range []string{"DataView", "TypeError", "Uint8Array", "BigInt64Array", "Promise"} {
		if env.globals[name]&(ir.TypeSpace|ir.ValueSpace) != ir.TypeSpace|ir.ValueSpace {
			t.Errorf("missing standard binding %s", name)
		}
	}
	if _, ok := env.members["string"]["map"]; ok {
		t.Fatal("array method leaked onto string")
	}
}

// +case=The SDK supplies the arity of mutable and readonly applications.
// +link=component://docs/frontend/typescript.md#标准库类型模型
func TestStandardCollections(t *testing.T) {
	for _, tc := range []struct {
		name, args, wrong string
		arity             int
	}{
		{"Map", "string,number", "string", 2},
		{"Set", "string", "string,number", 1},
	} {
		for _, name := range []string{tc.name, "Readonly" + tc.name} {
			got := declarationType(name + "<" + tc.args + ">")
			if !got.Known() || got.Intrinsic != ir.IntrinsicType("ecmascript."+tc.name) || len(got.Operands) != tc.arity {
				t.Fatalf("%s: %+v", name, got)
			}
			if bad := declarationType(name + "<" + tc.wrong + ">"); bad.Known() {
				t.Fatalf("%s accepted wrong arity: %+v", name, bad)
			}
		}
	}
}
