package types

import "github.com/compforge/codegraph/internal/ir"

// +spec=An unknown sibling does not shift a tuple slot. Written operands
// resolve in the original application before any outer substitutions.
// +link=component://docs/analysis.md#迭代与位置投影
func projectOperand(t ir.Type, slot int, read func(ir.ExpressionKey) (ir.Type, error), charge func(int) error) (ir.Type, error) {
	if slot < 0 {
		return ir.Type{}, nil
	}
	var operand ir.Type
	if at := t.Application; at.Path != "" {
		var err error
		operand, err = read(ir.ExpressionKey{Path: at.Path, Span: at.Span, Role: ir.TypeArgument, Slot: slot})
		if err != nil {
			return ir.Type{}, err
		}
	} else if slot < len(t.Operands) {
		operand = t.Operands[slot]
	}
	if !operand.Known() {
		return ir.Type{}, nil
	}
	operand.Confidence = operand.Confidence.Weaker(t.Confidence)
	return Substitute(operand, t.Bindings, read, charge)
}

// TupleOf preserves positions until an operation visits all slots.
func TupleOf(items ...ir.Type) ir.Type {
	confidence := ir.Constrained
	for _, item := range items {
		if item.Known() {
			confidence = confidence.Weaker(item.Confidence)
		}
	}
	return ir.Type{Intrinsic: ir.Tuple, Operands: items, Confidence: confidence}
}

func IterableOf(t ir.Type) ir.Type {
	if !t.Known() {
		return ir.Type{}
	}
	t.Layers = append([]ir.TypeLayer{ir.IterableLayer}, t.Layers...)
	t.Confidence = t.Confidence.Weaker(ir.Constrained)
	return t
}

// Projection reads through the active solver. Language rules determine
// which additional receiver types supply an iteration protocol.
type Projection struct {
	Read    func(ir.ExpressionKey) (ir.Type, error)
	Charge  func(int) error
	Arity   func(ir.SourceLocation) int
	Iterate func(ir.Type) ir.Type
}

func (p Projection) Argument(t ir.Type, slot int) (ir.Type, error) {
	if err := p.Charge(1); err != nil {
		return ir.Type{}, err
	}
	value, err := projectOperand(t, slot, p.Read, p.Charge)
	if value.Known() {
		value.Confidence = value.Confidence.Weaker(ir.Constrained)
	}
	return value, err
}

func ArrayElement(t ir.Type) ir.Type {
	if len(t.Layers) == 0 || t.Layers[0] != ir.ArrayLayer {
		return ir.Type{}
	}
	t.Layers = t.Layers[1:]
	return t
}

// Index selects a proven position. An iterator alone cannot justify a subscript.
func (p Projection) Index(t ir.Type, slot int) (ir.Type, error) {
	if len(t.Layers) > 0 {
		return ArrayElement(t), nil
	}
	if t.Intrinsic == ir.Tuple && len(t.Filters) == 0 {
		return p.Argument(t, slot)
	}
	return ir.Type{}, nil
}

// Binding selects a tuple slot, or one element of a uniform iterable.
func (p Projection) Binding(t ir.Type, slot int) (ir.Type, error) {
	// A fixed array binding has the same evidence as a literal subscript.
	// Only the general iteration protocol weakens the receiver proof.
	if item := ArrayElement(t); item.Known() {
		return item, nil
	}
	if len(t.Layers) == 0 && t.Intrinsic == ir.Tuple {
		return p.Index(t, slot)
	}
	return p.Element(t)
}

// +spec=Consume exactly one iteration step. Never infer an element from
// the name of a method or from an unproven constituent.
// +link=component://docs/analysis.md#迭代与位置投影
func (p Projection) Element(t ir.Type) (ir.Type, error) {
	if err := p.Charge(1); err != nil {
		return ir.Type{}, err
	}
	t.Confidence = t.Confidence.Weaker(ir.Constrained)
	if len(t.Layers) > 0 {
		if t.Layers[0] != ir.ArrayLayer && t.Layers[0] != ir.IterableLayer {
			return ir.Type{}, nil
		}
		t.Layers = t.Layers[1:]
		return t, nil
	}
	if len(t.Filters) != 0 {
		return ir.Type{}, nil
	}
	if t.Intrinsic == ir.Tuple {
		count := len(t.Operands)
		if t.Application.Path != "" {
			count = p.Arity(t.Application)
		}
		if err := p.Charge(count); err != nil {
			return ir.Type{}, err
		}
		parts := make([]ir.Type, count)
		for i := range parts {
			item, err := projectOperand(t, i, p.Read, p.Charge)
			if err != nil {
				return ir.Type{}, err
			}
			parts[i] = item
		}
		return Join(parts), nil
	}
	if p.Iterate != nil {
		return p.Iterate(t), nil
	}
	return ir.Type{}, nil
}
