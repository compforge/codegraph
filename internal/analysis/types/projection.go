package types

import (
	"math"

	"github.com/compforge/codegraph/internal/ir"
)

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
	var operand ir.Type
	var err error
	if view := t.TupleView; view != nil {
		if slot < 0 || slot > math.MaxInt-view.Start {
			return ir.Type{}, nil
		}
		if err := charge(1); err != nil {
			return ir.Type{}, err
		}
		pos := view.Start + slot
		switch {
		case pos < view.Split:
			operand, err = projectOperand(view.Prefix, pos, read, charge)
		case len(view.Tail.Layers) != 0:
			operand = ArrayElement(view.Tail)
		default:
			operand, err = projectOperand(view.Tail, pos-view.Split, read, charge)
		}
	} else {
		operand, err = argument(t.TypeReference, slot, read)
	}
	if err != nil || !operand.Known() {
		return ir.Type{}, err
	}
	operand.Confidence = operand.Confidence.Weaker(t.Confidence)
	operand, err = Substitute(operand, t.Bindings, read, charge)
	if err != nil || !operand.Known() || t.TupleView == nil {
		return operand, err
	}
	if t.TupleView.AwaitElements {
		operand, err = Awaited(operand, charge)
		if err != nil {
			return ir.Type{}, err
		}
	}
	return collectedElement(t.TupleView.CollectedElement, operand, read, charge)
}

func collectedElement(template *ir.Type, item ir.Type, read func(ir.ExpressionKey) (ir.Type, error), charge func(int) error) (ir.Type, error) {
	if template == nil || !item.Known() {
		return item, nil
	}
	t, err := Substitute(*template, modelArgument(item), read, charge)
	t.Confidence = t.Confidence.Weaker(item.Confidence)
	return t, err
}

// tupleWidth counts the positions required to cover an iteration. A
// uniform array tail contributes one representative even after slicing.
func (p Projection) tupleWidth(t ir.Type, skip int) int {
	if len(t.Layers) != 0 {
		return 1
	}
	if v := t.TupleView; v != nil {
		skip += v.Start
		return max(0, v.Split-skip) + p.tupleWidth(v.Tail, max(0, skip-v.Split))
	}
	if t.Application.Path != "" {
		return max(0, p.Arity(t.Application)-skip)
	}
	return max(0, len(t.Operands)-skip)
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
	Library             ir.Library
	Runtime             func(ir.Type) ir.RuntimeKinds
	EmptyAlternative    func(ir.ExpressionKey, ir.ExpressionKey) bool
	OmittedProperty     func(ir.ExpressionKey, string) bool
	PropertyConstraints func(ir.SymbolID) (ir.SlotConstraints, error)
	Property            func(ir.ExpressionKey, ir.Type, string) (ir.Type, error)
	Parameter           func(ir.Type, int) (ir.Type, error)
	Result              func(ir.Type) (ir.Type, error)
	Await               func(ir.Type, string) (ir.Type, error)
	CallbackSignature   func(ir.ExpressionKey) (ir.Type, error)
	Read                func(ir.ExpressionKey) (ir.Type, error)
	Charge              func(int) error
	IndexValue          func(ir.Type, ir.IntrinsicType) (ir.Type, error)
	Arity               func(ir.SourceLocation) int
	Iterate             func(ir.Type) (ir.Type, error)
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
	if isUnion(t) {
		return p.projectUnion(t, func(part ir.Type) (ir.Type, error) { return p.Index(part, slot) })
	}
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
	if isUnion(t) {
		return p.projectUnion(t, func(part ir.Type) (ir.Type, error) { return p.Binding(part, slot) })
	}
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

// +spec=Collect preserves a tuple's positions. Loading a single result
// must not require the other slots to have known types.
// +link=component://docs/analysis.md#迭代与位置投影
func (p Projection) Collect(t ir.Type, mode ir.IterationMode, template *ir.Type) (ir.Type, error) {
	if err := p.Charge(1); err != nil {
		return ir.Type{}, err
	}
	if isUnion(t) {
		return p.projectUnion(t, func(part ir.Type) (ir.Type, error) { return p.Collect(part, mode, template) })
	}
	if mode&ir.SyncIteration != 0 && len(t.Layers) == 0 && len(t.Filters) == 0 {
		if emptyArray(t) {
			return t, nil
		}
		if t.Intrinsic == ir.Tuple {
			if mode&ir.AwaitYield == 0 && template == nil {
				return t, nil
			}
			return ir.Type{Intrinsic: ir.Tuple, TupleView: &ir.TupleView{Tail: t, AwaitElements: mode&ir.AwaitYield != 0, CollectedElement: template}, Confidence: t.Confidence.Weaker(ir.Constrained)}, nil
		}
	}
	element, err := p.Yield(t, mode)
	if err != nil || !element.Known() {
		return ir.Type{}, err
	}
	element, err = collectedElement(template, element, p.Read, p.Charge)
	if err != nil || !element.Known() {
		return ir.Type{}, err
	}
	return ArrayOf(element), nil
}

func isUnion(t ir.Type) bool {
	return len(t.Layers) == 0 && len(t.Filters) == 0 && t.Compound != nil && t.Compound.Kind == ir.Union
}

// Distribute evaluates each bare union alternative with its own bindings.
// An outer container is one receiver, even when its element is a union.
func (p Projection) Distribute(t ir.Type, apply func(ir.Type) (ir.Type, error)) (ir.Type, error) {
	if !isUnion(t) {
		return apply(t)
	}
	return p.projectUnion(t, func(part ir.Type) (ir.Type, error) { return p.Distribute(part, apply) })
}

// Project before joining so a skipped tuple position never contributes
// to the result, even when each alternative has a different prefix.
func (p Projection) projectUnion(t ir.Type, project func(ir.Type) (ir.Type, error)) (ir.Type, error) {
	if err := p.Charge(len(t.Compound.Parts)); err != nil {
		return ir.Type{}, err
	}
	parts := make([]ir.Type, len(t.Compound.Parts))
	for i, part := range t.Compound.Parts {
		item, err := project(part)
		if err != nil || !item.Known() {
			return ir.Type{}, err
		}
		parts[i] = item
	}
	result := Join(parts)
	result.Confidence = result.Confidence.Weaker(t.Confidence)
	return result, nil
}

// +spec=Consume one iteration step on every possible source. The caller
// selects the protocol. Awaiting a yield is independent of advancing the iterator.
// +link=component://docs/analysis.md#迭代与位置投影
func (p Projection) Yield(t ir.Type, mode ir.IterationMode) (ir.Type, error) {
	if err := p.Charge(1); err != nil {
		return ir.Type{}, err
	}
	t.Confidence = t.Confidence.Weaker(ir.Constrained)
	if isUnion(t) {
		return p.projectUnion(t, func(part ir.Type) (ir.Type, error) { return p.Yield(part, mode) })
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
		count := p.tupleWidth(t, 0)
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
