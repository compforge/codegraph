package types

import (
	"slices"

	"github.com/compforge/codegraph/internal/ir"
)

// +spec=All participating arguments must agree before a slot can produce
// a proof. An incomplete solve must not publish a transient first match.
// +link=component://docs/analysis.md#泛型实参推导
func InferArgument(path string, args []ir.Span, constraints []ir.InferenceConstraint, read func(ir.ExpressionKey) (ir.Type, error), charge func(int) error) (ir.Type, error) {
	var result ir.Type
	for _, c := range constraints {
		if err := charge(1 + len(c.Path)); err != nil {
			return ir.Type{}, err
		}
		if c.Argument < 0 || c.Argument >= len(args) {
			return ir.Type{}, nil
		}
		t, err := read(ir.ExpressionKey{Path: path, Span: args[c.Argument]})
		if err != nil || !t.Known() {
			return ir.Type{}, err
		}
		for _, step := range c.Path {
			if !slices.Equal(t.Layers, step.Layers) || t.Symbol != step.Symbol || t.Intrinsic != step.Intrinsic || len(t.Filters) != 0 {
				return ir.Type{}, nil
			}
			t, err = projectOperand(t, step.Slot, read, charge)
			if err != nil || !t.Known() {
				return ir.Type{}, err
			}
		}
		if len(t.Layers) < len(c.Layers) || !slices.Equal(t.Layers[:len(c.Layers)], c.Layers) {
			return ir.Type{}, nil
		}
		t.Layers = t.Layers[len(c.Layers):]
		if result.Known() {
			if !result.SameType(t) {
				return ir.Type{}, nil
			}
			t.Confidence = t.Confidence.Weaker(result.Confidence)
		}
		result = t
		result.Confidence = result.Confidence.Weaker(ir.Constrained)
	}
	return result, nil
}
