package types

import (
	"errors"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=An array check recovers a shape but not an element. A type
// exclusion cannot manufacture a receiver for an opaque operand.
// +link=component://docs/analysis.md#运行时类型检查
func TestRuntimeAlternatives(t *testing.T) {
	unknown := ir.Type{Intrinsic: ir.Unknown, Confidence: ir.Constrained}
	number := ir.Type{Intrinsic: ir.Number, Confidence: ir.Constrained}
	null := ir.Type{Intrinsic: ir.Null, Confidence: ir.Constrained}
	nullable := number
	nullable.Nullable = true
	object := ir.MayBeObject | ir.MayBeNull | ir.MayBeArray
	g := ir.NewValueGraph(50)
	p := Projection{Charge: g.Charge}
	for _, tc := range []struct {
		input ir.Type
		kinds ir.RuntimeKinds
		want  ir.Type
	}{
		{unknown, ir.MayBeNumber, number},
		{unknown, ir.AnyRuntimeKind &^ ir.MayBeNumber, unknown},
		{unknown, ir.MayBeArray, ArrayOf(unknown)},
		{unknown, object, unknown},
		{nullable, object, null},
		{Join([]ir.Type{null, number}), object, null},
		{ArrayOf(number), object, ArrayOf(number)},
		{ArrayOf(number), ir.MayBeNumber, ir.Type{Intrinsic: ir.Never}},
	} {
		if got, err := p.restrictRuntime(tc.input, tc.kinds); err != nil || !got.SameType(tc.want) {
			t.Fatalf("kinds %v: got %v, want %v, err %v", tc.kinds, got, tc.want, err)
		}
	}
}

// +case=A path test distinguishes null and undefined and cannot strip
// alternatives from elements behind a container layer.
// +link=component://docs/analysis.md#空值收窄
func TestNullishAlternatives(t *testing.T) {
	value := func(kind ir.IntrinsicType) ir.Type { return ir.Type{Intrinsic: kind, Confidence: ir.Constrained} }
	text, null, undefined := value(ir.String), value(ir.Null), value(ir.Undefined)
	input := Join([]ir.Type{text, null, undefined})
	for _, tc := range []struct {
		name    string
		allowed ir.RuntimeKinds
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
			cond := ir.FlowCondition{{Kind: ir.RuntimeCheck, Positive: true, Kinds: tc.allowed, Path: "item"}}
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
	if got, err := p.restrictRuntime(annotation, ir.MayBeUndefined); err != nil || !got.SameType(undefined) {
		t.Fatal(got, err)
	}
	if got, err := p.restrictRuntime(annotation, ir.Nullish); err != nil || !got.SameType(Join([]ir.Type{null, undefined})) {
		t.Fatal(got, err)
	}
	if got, err := p.restrictRuntime(annotation, ir.MayBePresent|ir.MayBeNull); err != nil || !got.Nullable {
		t.Fatal(got, err)
	}
	graph := ir.NewValueGraph(3)
	r := Refinement{Values: &graph}
	cond := ir.FlowCondition{{Kind: ir.RuntimeCheck, Positive: true, Kinds: ir.MayBePresent}}
	got, err := r.Apply(input, "", cond)
	var limit *ir.LimitError
	if !errors.As(err, &limit) || limit.Resource != "TypeSteps" || got.Known() {
		t.Fatal(got, err)
	}
}
