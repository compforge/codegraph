package types

import (
	"github.com/compforge/codegraph/internal/compiler/ir"
)

// +spec=An unknown sibling does not shift a tuple slot. Written operands
// resolve in the original application before any outer substitutions.
// +link=component://docs/compiler/analysis.md#迭代与位置投影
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
