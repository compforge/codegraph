package types

import (
	"testing"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

// +case=An impossible alternative disappears from a union. A missing
// input blocks it. A container with no possible elements still exists.
// +link=component://docs/compiler/analysis.md#类型归约
func TestNeverReduction(t *testing.T) {
	empty := ir.Type{Intrinsic: ir.Never, Confidence: ir.Speculative}
	value := ir.Type{Intrinsic: ir.Number, Confidence: ir.Exact}
	if !empty.Known() || ArrayOf(empty).IsNever() {
		t.Fatal(empty)
	}
	for _, union := range []ir.Type{Join([]ir.Type{empty, value}), Compose(ir.Union, []ir.Type{value, empty})} {
		if !union.SameType(value) || union.Confidence != ir.Speculative {
			t.Fatal(union)
		}
	}
	if !Compose(ir.Intersection, []ir.Type{empty, value}).IsNever() || !Join([]ir.Type{empty, empty}).IsNever() {
		t.Fatal("lost a proven empty type")
	}
	if Join([]ir.Type{empty, {}}).Known() {
		t.Fatal("unknown input reduced to never")
	}
}

// +case=Explicit top can pass through a generic application, but an
// absent solver input cannot take part in a join.
// +link=component://docs/compiler/analysis.md#部分类型信息
func TestUnknownReduction(t *testing.T) {
	top := ir.Type{Intrinsic: ir.Unknown, Confidence: ir.Speculative}
	bottom := ir.Type{Intrinsic: ir.Never, Confidence: ir.Exact}
	value := ir.Type{Intrinsic: ir.Number, Confidence: ir.Exact}
	if !top.Known() || ArrayOf(top).IsUnknown() || Join([]ir.Type{top, {}}).Known() {
		t.Fatal("top, array and pending input must remain distinct")
	}
	if got := Join([]ir.Type{value, top}); !got.IsUnknown() || got.Confidence != ir.Speculative {
		t.Fatal(got)
	}
	if got := Compose(ir.Intersection, []ir.Type{value, top}); !got.SameType(value) || got.Confidence != ir.Speculative {
		t.Fatal(got)
	}
	if !Compose(ir.Intersection, []ir.Type{top, top}).IsUnknown() ||
		!Compose(ir.Intersection, []ir.Type{bottom, top}).IsNever() ||
		!Compose(ir.Union, []ir.Type{top, bottom}).IsUnknown() {
		t.Fatal("top and bottom identities")
	}
}
