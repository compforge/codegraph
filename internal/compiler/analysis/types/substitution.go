// Package types implements type operations over immutable semantic facts.
package types

import (
	"slices"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

// +spec=Read an argument at its application site, then interpret it under
// the remaining outer bindings. Never specialize the shared declaration.
// +link=component://docs/compiler/analysis.md#泛型实例化
func Substitute(t ir.Type, frames ir.TypeMapper, read func(ir.ExpressionKey) (ir.Type, error), charge func(int) error) (ir.Type, error) {
	if len(frames) == 0 || !t.Known() {
		return t, nil
	}
	if !t.Parameter.Valid() && t.Compound == nil && t.TupleView == nil && t.Application.Path == "" && t.Structural.Path == "" && len(t.Operands) == 0 {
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
			slot := t.Parameter.Slot
			if b.Single {
				if b.Slot != slot {
					continue
				}
				slot = 0
			}
			var operand ir.Type
			var err error
			switch d := b.Defaults; {
			case d != nil && slot >= d.End:
				return ir.Type{}, nil
			case d != nil && slot >= d.First:
				operand, err = DefaultArgument(b, slot, read, charge)
			default:
				operand, err = argument(b.TypeReference, slot, read)
			}
			if err != nil || !operand.Known() {
				return ir.Type{}, err
			}
			arg, err := Substitute(operand, frames[i+1:], read, charge)
			if err != nil || !arg.Known() {
				return ir.Type{}, err
			}
			return wrap(arg, t, t.Confidence.Weaker(ir.Constrained)), nil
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
		return wrap(Compose(t.Compound.Kind, parts), t, t.Confidence), nil
	}
	if t.Application.Path != "" && len(t.Operands) > 0 {
		if err := charge(len(t.Operands)); err != nil {
			return ir.Type{}, err
		}
		t.Operands = slices.Clone(t.Operands)
		for i, part := range t.Operands {
			next, err := Substitute(part, frames, read, charge)
			if err != nil || !next.Known() {
				return ir.Type{}, err
			}
			t.Operands[i] = next
		}
	}
	// Applications, synthesized tuples and structural members can still mention outer
	// parameters. Keep their operands lazy until a particular member is read.
	t.Bindings = slices.Concat(t.Bindings, frames)
	return t, nil
}

// +spec=Instantiate a declaration's default with only its earlier arguments.
// Keep this prefix on lazy types so a nested reference cannot bypass it.
// +link=component://docs/compiler/analysis.md#泛型默认实参
func DefaultArgument(frame ir.Substitution, slot int, read func(ir.ExpressionKey) (ir.Type, error), charge func(int) error) (ir.Type, error) {
	if err := charge(1); err != nil {
		return ir.Type{}, err
	}
	param := ir.TypeParameter{Owner: frame.Owner, Slot: slot}
	template, err := read(param.DefaultKey())
	if err != nil || !template.Known() {
		return ir.Type{}, err
	}
	first := slot
	if frame.Defaults != nil {
		first = frame.Defaults.First
	}
	frame.Defaults = &ir.DefaultRange{First: first, End: slot}
	t, err := Substitute(template, ir.TypeMapper{frame}, read, charge)
	t.Confidence = t.Confidence.Weaker(ir.Constrained)
	return t, err
}
