package ecmascript

import (
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

// +case=Declaration IDs remain distinct from opaque imports and primitives.
// A declaration summary can identify an element without a repository node.
// +link=component://docs/frontend/typescript.md#声明环境
func TestDeclarationEnvironmentTypes(t *testing.T) {
	for _, tc := range []struct {
		ref, id   string
		intrinsic ir.IntrinsicType
		array     bool
	}{
		{"t1", "t1", "declaration:t1", false},
		{"t1[]", "", "declaration:t1", true},
		{"string", "", ir.String, false},
		{"?[]", "", ir.Unknown, true},
		{"?", "", "", false},
	} {
		got := declarationType(tc.ref)
		array := len(got.Layers) > 0 && got.Layers[0] == ir.ArrayLayer
		if got.DeclarationID() != tc.id || got.Intrinsic != tc.intrinsic || array != tc.array || got.IsExternal() {
			t.Errorf("%s: %+v", tc.ref, got)
		}
	}
}

// +case=Nullability of the container does not change its element identity.
// +link=component://docs/frontend/typescript.md#声明环境
func TestNullableDeclarationTypes(t *testing.T) {
	for _, ref := range []string{"string", "t1", "t1[]", "Promise<t1>", "?[]"} {
		want := declarationType(ref)
		value := declarationType("Nullable<" + ref + ">")
		if !value.Nullable || want.Nullable || value.Intrinsic != want.Intrinsic || !slices.Equal(value.Layers, want.Layers) {
			t.Errorf("%s: %+v", ref, value)
		}
	}
}
