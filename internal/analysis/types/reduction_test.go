package types

import (
	"errors"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=An impossible alternative disappears from a union. A missing
// input blocks it. A container with no possible elements still exists.
// +link=component://docs/analysis.md#类型归约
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
// +link=component://docs/analysis.md#部分类型信息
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

// +case=An exhausted budget cannot expose the prefix of a product. Reusing
// the same input with enough steps recovers every distinct combination.
// +link=component://docs/analysis.md#类型归约
func TestProductReduction(t *testing.T) {
	shape := func(path string) ir.Type {
		return ir.Type{Structural: ir.ExpressionKey{Path: path}, Confidence: ir.Exact}
	}
	left := Compose(ir.Union, []ir.Type{shape("a"), shape("b"), shape("a")})
	right := Compose(ir.Union, []ir.Type{shape("x"), shape("y")})
	product := Compose(ir.Intersection, []ir.Type{left, right})
	limit := ir.NewValueGraph(128)
	e := Evaluation{Projection: Projection{Charge: limit.Charge}}
	parts, err := e.alternatives(product)
	if err != nil || len(parts) != 4 {
		t.Fatal(len(parts), err)
	}
	small := ir.NewValueGraph(limit.Steps - 1)
	e.Charge = small.Charge
	var exceeded *ir.LimitError
	if partial, err := e.alternatives(product); !errors.As(err, &exceeded) || len(partial) != 0 {
		t.Fatal(partial, err)
	}
	if len(left.Compound.Parts) != 3 {
		t.Fatal("mutated a shared operand")
	}
}
