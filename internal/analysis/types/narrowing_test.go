package types

import (
	"errors"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=A path test distinguishes null and undefined and cannot strip
// alternatives from elements behind a container layer.
// +link=component://docs/analysis.md#空值收窄
func TestNullishAlternatives(t *testing.T) {
	value := func(kind ir.IntrinsicType) ir.Type { return ir.Type{Intrinsic: kind, Confidence: ir.Constrained} }
	text, null, undefined := value(ir.String), value(ir.Null), value(ir.Undefined)
	input := Join([]ir.Type{text, null, undefined})
	for _, tc := range []struct {
		name    string
		allowed ir.Nullability
		want    ir.Type
	}{
		{"present", ir.MayBePresent, text},
		{"not null", ir.MayBePresent | ir.MayBeUndefined, Join([]ir.Type{text, undefined})},
		{"not undefined", ir.MayBePresent | ir.MayBeNull, Join([]ir.Type{text, null})},
		{"null", ir.MayBeNull, null},
		{"undefined", ir.MayBeUndefined, undefined},
		{"empty", ir.Nullish, Join([]ir.Type{null, undefined})},
		{"contradiction", 0, value(ir.Never)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cond := ir.FlowCondition{{Kind: ir.NullishCheck, Positive: true, Nullability: tc.allowed, Path: "item"}}
			graph := ir.NewValueGraph(20)
			r := Refinement{Values: &graph}
			got, err := r.Apply(input, "item", cond)
			if err != nil || !got.SameType(tc.want) {
				t.Fatal(got, err)
			}
			got, err = r.Apply(input, "items", cond)
			if err != nil || !got.SameType(input) {
				t.Fatal(got, err)
			}
		})
	}
	p := Projection{}
	array := ArrayOf(input)
	if got, err := p.NonNullable(array); err != nil || !got.SameType(array) {
		t.Fatal(got, err)
	}
	annotation := text
	annotation.Nullable = true
	if got, err := p.restrictNullability(annotation, ir.MayBeUndefined); err != nil || !got.SameType(undefined) {
		t.Fatal(got, err)
	}
	if got, err := p.restrictNullability(annotation, ir.Nullish); err != nil || !got.SameType(Join([]ir.Type{null, undefined})) {
		t.Fatal(got, err)
	}
	if got, err := p.restrictNullability(annotation, ir.MayBePresent|ir.MayBeNull); err != nil || !got.Nullable {
		t.Fatal(got, err)
	}
	graph := ir.NewValueGraph(3)
	r := Refinement{Values: &graph}
	cond := ir.FlowCondition{{Kind: ir.NullishCheck, Positive: true, Nullability: ir.MayBePresent}}
	got, err := r.Apply(input, "", cond)
	var limit *ir.LimitError
	if !errors.As(err, &limit) || limit.Resource != "TypeSteps" || got.Known() {
		t.Fatal(got, err)
	}
}
