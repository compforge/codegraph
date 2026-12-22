package module

import (
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=An indexed model can return a different, non-recursive type.
// Its key domain and runtime refinement are independent.
// +link=component://docs/analysis.md#索引签名
func TestLibraryIndex(t *testing.T) {
	const table ir.IntrinsicType = "example.StringTable"
	text := ir.Type{Intrinsic: ir.String, Confidence: ir.Constrained}
	library := ir.Library{Types: map[ir.IntrinsicType]ir.LibraryType{
		table: {Index: &ir.LibraryIndex{Keys: []ir.IntrinsicType{ir.Number}, Value: text}},
	}}
	input := ir.Type{Intrinsic: table, Confidence: ir.Constrained}
	index := library.Index(input)
	if index == nil || !slices.Equal(index.Keys, []ir.IntrinsicType{ir.Number}) || !index.Value.SameType(text) {
		t.Fatalf("index: %+v", index)
	}
	if library.IsDynamic(input) {
		t.Fatal("an index cannot establish a dynamic value")
	}
	input.Layers = []ir.TypeLayer{ir.ArrayLayer}
	if library.Index(input) != nil {
		t.Fatal("element index escaped its container")
	}
}
