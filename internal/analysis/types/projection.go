package types

import (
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
