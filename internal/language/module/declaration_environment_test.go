package module

import (
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=Declaration IDs remain distinct from opaque imports and primitives.
// A shared library return can identify an element without a repository node.
// +link=component://docs/languages.md#声明环境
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
		if got.DeclarationID() != tc.id || got.Intrinsic != tc.intrinsic || wrappedBy(got, ir.ArrayLayer) != tc.array || got.IsExternal() {
			t.Errorf("%s: %+v", tc.ref, got)
		}
	}
}
