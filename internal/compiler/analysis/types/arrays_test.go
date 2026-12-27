package types

import (
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

// +case=An empty array has no element candidate. An unresolved operand
// blocks the join, and a scalar remains a distinct union constituent.
// +link=component://docs/compiler/analysis.md#数组元素类型
func TestArrayJoin(t *testing.T) {
	empty := ir.Type{Intrinsic: ir.EmptyArray, Confidence: ir.Constrained}
	number := ir.Type{Intrinsic: ir.Number, Confidence: ir.Exact}
	if !empty.Known() || empty.SameType(number) || empty.SameType(ir.Type{}) {
		t.Fatal(empty)
	}
	rows := ir.Type{Symbol: ir.SymbolID{Anchor: ir.DeclarationRef("model", 0)}, Layers: []ir.TypeLayer{ir.ArrayLayer}, Confidence: ir.Exact}
	for _, operands := range [][]ir.Type{{empty, rows}, {rows, empty}, {empty, rows, empty}} {
		if got := Join(operands); !got.SameType(rows) || got.Confidence != ir.Constrained {
			t.Fatal(got)
		}
	}
	if got := Join([]ir.Type{empty, empty}); !got.SameType(empty) {
		t.Fatal(got)
	}
	if got := Join([]ir.Type{rows, {}, empty}); got.Known() {
		t.Fatal(got)
	}
	if got := Join([]ir.Type{number, empty}); got.Compound == nil || len(got.Compound.Parts) != 2 || len(got.Layers) != 0 {
		t.Fatal(got)
	}
	other := rows
	other.Symbol.Anchor = ir.DeclarationRef("model", 1)
	other.Confidence = ir.Speculative
	got := Join([]ir.Type{rows, empty, other})
	if got.Confidence != ir.Speculative || !slices.Equal(got.Layers, rows.Layers) || got.Compound == nil || got.Compound.Kind != ir.Union || len(got.Compound.Parts) != 2 {
		t.Fatal(got)
	}
	for i, part := range got.Compound.Parts {
		if part.Symbol.Anchor.Declaration != i || len(part.Layers) != 0 {
			t.Fatal(part)
		}
	}
}
