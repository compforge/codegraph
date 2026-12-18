// Package types implements type operations over immutable semantic facts.
package types

import (
	"slices"

	"github.com/compforge/codegraph/internal/ir"
)

// +spec=Read an argument at its application site, then interpret it under
// the remaining outer bindings. Never specialize the shared declaration.
// +link=component://docs/analysis.md#泛型实例化
func Substitute(t ir.Type, frames ir.TypeMapper, read func(ir.ExpressionKey) (ir.Type, error), charge func(int) error) (ir.Type, error) {
	if len(frames) == 0 || !t.Known() {
		return t, nil
	}
	if !t.Parameter.Valid() && t.Compound == nil && t.Application.Path == "" && t.Structural.Path == "" && len(t.Operands) == 0 {
		return t, nil
	}
	if err := charge(1 + len(frames) + len(t.Bindings)); err != nil {
		return ir.Type{}, err
	}
	if t.Parameter.Valid() {
		for i, b := range frames {
			if b.Owner != t.Parameter.Owner {
				continue
			}
			operand, err := argument(b.TypeReference, t.Parameter.Slot, read)
			if err != nil || !operand.Known() {
				return ir.Type{}, err
			}
			arg, err := Substitute(operand, frames[i+1:], read, charge)
			if err != nil || !arg.Known() {
				return ir.Type{}, err
			}
			return Wrap(arg, ir.ValueExpr{Layers: t.Layers, MemberRules: t.MemberRules}, t.Confidence.Weaker(ir.Constrained)), nil
		}
		return t, nil
	}
	if t.Compound != nil {
		parts := make([]ir.Type, 0, len(t.Compound.Parts))
		for _, part := range t.Compound.Parts {
			next, err := Substitute(part, frames, read, charge)
			if err != nil {
				return ir.Type{}, err
			}
			if next.Known() {
				parts = append(parts, next)
			}
		}
		if len(parts) != len(t.Compound.Parts) {
			return ir.Type{}, nil
		}
		return Wrap(Compose(t.Compound.Kind, parts), ir.ValueExpr{Layers: t.Layers, MemberRules: t.MemberRules}, t.Confidence), nil
	}
	// Applications, synthesized tuples and structural members can still mention outer
	// parameters. Keep their operands lazy until a particular member is read.
	t.Bindings = slices.Concat(t.Bindings, frames)
	return t, nil
}
