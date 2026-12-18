package types

import (
	"slices"

	"github.com/compforge/codegraph/internal/ir"
)

// +spec=All participating arguments must agree before a slot can produce
// a proof. An incomplete solve must not publish a transient first match.
// +link=component://docs/analysis.md#泛型实参推导
func (p Projection) InferArgument(path string, args []ir.Span, constraints []ir.InferenceConstraint) (ir.Type, error) {
	return p.infer(constraints, func(c ir.InferenceConstraint) (ir.Type, error) {
		if c.Argument < 0 || c.Argument >= len(args) {
			return ir.Type{}, nil
		}
		read := p.Read
		if c.CallbackResult {
			read = p.CallbackResult
		}
		return read(ir.ExpressionKey{Path: path, Span: args[c.Argument]})
	})
}

// InferResult matches the declared result pattern against its use site's
// expected type. The inferred value of the call cannot supply this evidence.
func (p Projection) InferResult(expected ir.ExpressionKey, constraints []ir.InferenceConstraint) (ir.Type, error) {
	return p.infer(constraints, func(ir.InferenceConstraint) (ir.Type, error) { return p.Read(expected) })
}

func (p Projection) infer(constraints []ir.InferenceConstraint, source func(ir.InferenceConstraint) (ir.Type, error)) (ir.Type, error) {
	var result ir.Type
	for _, c := range constraints {
		if err := p.Charge(1 + len(c.Path)); err != nil {
			return ir.Type{}, err
		}
		t, err := source(c)
		if err != nil || !t.Known() {
			return ir.Type{}, err
		}
		for _, step := range c.Path {
			if step.Signature != 0 {
				if !slices.Equal(t.Layers, step.Layers) || len(t.Filters) != 0 {
					return ir.Type{}, nil
				}
				t.Layers = nil
				t, err = p.Signature(t, step.Signature)
				if err == nil && t.Known() && step.Signature == ir.ParameterTypes {
					t, err = p.Argument(t, step.Slot)
				}
			} else if step.Index {
				if len(t.Layers) < len(step.Layers) || !slices.Equal(t.Layers[:len(step.Layers)], step.Layers) {
					return ir.Type{}, nil
				}
				t.Layers = t.Layers[len(step.Layers):]
				t, err = p.Key(t, step.Key)
			} else {
				if !slices.Equal(t.Layers, step.Layers) || t.Symbol != step.Symbol || t.Intrinsic != step.Intrinsic || len(t.Filters) != 0 {
					return ir.Type{}, nil
				}
				t, err = projectOperand(t, step.Slot, p.Read, p.Charge)
			}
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
