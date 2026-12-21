package module

import (
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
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
		got := (ir.Library{}).DeclarationType(tc.ref)
		if got.DeclarationID() != tc.id || got.Intrinsic != tc.intrinsic || wrappedBy(got, ir.ArrayLayer) != tc.array || got.IsExternal() {
			t.Errorf("%s: %+v", tc.ref, got)
		}
	}
}

// +case=Omitting an argument is different from supplying an empty object.
// A dynamic value cannot disambiguate two incompatible return types.
// +link=component://docs/languages.md#声明环境
func TestDeclarationSignatureOptions(t *testing.T) {
	sigs := []pkg.DeclarationSignature{
		{Min: 0, Max: 1, Result: "string", Options: []pkg.DeclarationOption{{Property: "mode", Kind: "string", Value: "true", Required: true}}},
		{Min: 0, Max: 1, Result: "number", Options: []pkg.DeclarationOption{{Property: "mode", Kind: "boolean", Value: "true"}}},
	}
	at := ir.Span{Start: 1, End: 3}
	for _, tc := range []struct {
		name   string
		args   []ir.Span
		fields map[string]ir.ObjectField
		want   string
	}{
		{"omitted", nil, nil, ""},
		{"empty", []ir.Span{at}, nil, "number"},
		{"dynamic", []ir.Span{at}, map[string]ir.ObjectField{"mode": {}}, ""},
		{"string", []ir.Span{at}, map[string]ir.ObjectField{"mode": {Literal: &ir.Literal{Kind: "string", Value: "true"}}}, "string"},
		{"neither", []ir.Span{at}, map[string]ir.ObjectField{"mode": {Literal: &ir.Literal{Kind: "boolean", Value: "false"}}}, ""},
	} {
		got, ok := selectDeclarationSignature(sigs, tc.args, map[ir.Span]ir.ObjectLiteral{at: {Fields: tc.fields}})
		if ok != (tc.want != "") || got.Result != tc.want {
			t.Errorf("%s: %v %v", tc.name, got, ok)
		}
	}
}

// +case=Nullability of the container does not change its element identity.
// +link=component://docs/languages.md#声明环境
func TestNullableDeclarationTypes(t *testing.T) {
	for _, ref := range []string{"string", "t1", "t1[]", "Promise<t1>", "?[]"} {
		want := (ir.Library{}).DeclarationType(ref)
		value := (ir.Library{}).DeclarationType("Nullable<" + ref + ">")
		if !value.Nullable || want.Nullable || value.Intrinsic != want.Intrinsic || !slices.Equal(value.Layers, want.Layers) {
			t.Errorf("%s: %+v", ref, value)
		}
	}
}
