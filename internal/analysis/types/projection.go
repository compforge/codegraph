package types

import "github.com/compforge/codegraph/internal/ir"

// +spec=An unknown sibling does not shift a tuple slot. Written operands
// resolve in the original application before any outer substitutions.
// +link=component://docs/analysis.md#迭代与位置投影
func argument(ref ir.TypeReference, slot int, read func(ir.ExpressionKey) (ir.Type, error)) (ir.Type, error) {
	if slot < 0 {
		return ir.Type{}, nil
	}
	if at := ref.Application; at.Path != "" {
		return read(ir.ExpressionKey{Path: at.Path, Span: at.Span, Role: ir.TypeArgument, Slot: slot})
	}
	if slot < len(ref.Operands) {
		return ref.Operands[slot], nil
	}
	return ir.Type{}, nil
}

func projectOperand(t ir.Type, slot int, read func(ir.ExpressionKey) (ir.Type, error), charge func(int) error) (ir.Type, error) {
	// A pending alternative was already instantiated when it was split
	// from its union. Only subsequent substitutions apply to that input.
	if t.Application.Path != "" && slot >= 0 && slot < len(t.Operands) {
		return t.Operands[slot], nil
	}
	operand, err := argument(t.TypeReference, slot, read)
	if err != nil || !operand.Known() {
		return ir.Type{}, err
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
	return ir.Type{Intrinsic: ir.Tuple, TypeReference: ir.TypeReference{Operands: items}, Confidence: confidence}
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
	Signature      func(ir.Type, ir.TypeOperator) (ir.Type, error)
	CallbackResult func(ir.ExpressionKey) (ir.Type, error)
	Read           func(ir.ExpressionKey) (ir.Type, error)
	Charge         func(int) error
	IndexValue     func(ir.Type, ir.IntrinsicType) (ir.Type, error)
	Arity          func(ir.SourceLocation) int
	Iterate        func(ir.Type) (ir.Type, error)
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
	return p.Key(t, ir.Number)
}

func (p Projection) Key(t ir.Type, key ir.IntrinsicType) (ir.Type, error) {
	if key == ir.Number && len(t.Layers) > 0 {
		return ArrayElement(t), nil
	}
	if p.IndexValue != nil && (len(t.Layers) == 0 || key == "") {
		return p.IndexValue(t, key)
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
	return p.Yield(t, ir.SyncIteration)
}

// +spec=Consume one iteration step on every possible source. The caller
// selects the protocol. Awaiting a yield is independent of advancing the iterator.
// +link=component://docs/analysis.md#迭代与位置投影
func (p Projection) Yield(t ir.Type, mode ir.IterationMode) (ir.Type, error) {
	if err := p.Charge(1); err != nil {
		return ir.Type{}, err
	}
	t.Confidence = t.Confidence.Weaker(ir.Constrained)
	if len(t.Layers) == 0 && len(t.Filters) == 0 && t.Compound != nil && t.Compound.Kind == ir.Union {
		if err := p.Charge(len(t.Compound.Parts)); err != nil {
			return ir.Type{}, err
		}
		parts := make([]ir.Type, len(t.Compound.Parts))
		for i, part := range t.Compound.Parts {
			item, err := p.Yield(part, mode)
			if err != nil || !item.Known() {
				return ir.Type{}, err
			}
			parts[i] = item
		}
		result := Join(parts)
		result.Confidence = result.Confidence.Weaker(t.Confidence)
		return result, nil
	}
	item, err := p.iterationElement(t, mode)
	if err != nil || mode&ir.AwaitYield == 0 {
		return item, err
	}
	return Awaited(item, p.Charge)
}

func (p Projection) iterationElement(t ir.Type, mode ir.IterationMode) (ir.Type, error) {
	if len(t.Layers) > 0 && t.Layers[0] == ir.AsyncIterableLayer {
		if mode&ir.AsyncIteration == 0 {
			return ir.Type{}, nil
		}
		t.Layers = t.Layers[1:]
		return t, nil
	}
	if mode&ir.SyncIteration == 0 {
		return ir.Type{}, nil
	}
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
		return p.Iterate(t)
	}
	return ir.Type{}, nil
}
