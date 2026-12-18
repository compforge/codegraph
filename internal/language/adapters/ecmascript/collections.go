package ecmascript

import (
	"github.com/compforge/codegraph/internal/analysis/types"
	"github.com/compforge/codegraph/internal/ir"
)

const mapType ir.IntrinsicType = "ecmascript.Map"

type collectionSignatures struct{}

// Map iteration has the same ordered operands as its written application.
// Keep them lazy so an unknown key does not hide a known value.
func (collectionSignatures) IterationElement(t ir.Type) ir.Type {
	if t.Intrinsic != mapType || len(t.Layers) != 0 {
		return ir.Type{}
	}
	t.Intrinsic = ir.Tuple
	t.Filters = nil
	return t
}

// +spec=Library signatures supply result types only for proven receivers.
// +link=component://docs/analysis.md#迭代与位置投影
func (s collectionSignatures) MethodResult(t ir.Type, name string, p types.Projection) (ir.Type, error) {
	if item := types.ArrayElement(t); item.Known() {
		index := ir.Type{Intrinsic: ir.Number, Confidence: t.Confidence.Weaker(ir.Constrained)}
		switch name {
		case "entries":
			return types.IterableOf(types.TupleOf(index, item)), nil
		case "keys":
			return types.IterableOf(index), nil
		case "values":
			return types.IterableOf(item), nil
		}
	}
	if len(t.Layers) == 0 && t.Intrinsic == mapType && t.AllowsMember(name) {
		switch name {
		case "entries":
			return types.IterableOf(s.IterationElement(t)), nil
		case "get", "keys", "values":
			slot := 1
			if name == "keys" {
				slot = 0
			}
			item, err := p.Argument(t, slot)
			if err != nil || name == "get" {
				return item, err
			}
			return types.IterableOf(item), nil
		}
	}
	return ir.Type{}, nil
}
