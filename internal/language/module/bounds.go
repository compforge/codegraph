package module

import (
	"github.com/compforge/codegraph/internal/analysis/inference"
	"github.com/compforge/codegraph/internal/analysis/types"
	"github.com/compforge/codegraph/internal/ir"
)

// A bound is a demand-driven input. Reading another bound here registers
// a solver dependency, even when the other slot has not been solved yet.
func (v *valueResolver) typeBound(site ir.ExpressionKey, read inference.ReadType) (ir.TypeSet, error) {
	f := v.files[site.Path]
	expr := f.Values.TypeBounds[site]
	declared, err := v.declared(f, expr, read)
	if err == nil {
		declared, err = v.evaluate(declared, read)
	}
	if err != nil || !declared.Known() {
		return nil, err
	}
	bound, err := v.apparentType(declared, read)
	if err != nil || !bound.Known() {
		return nil, err
	}
	return ir.TypeSet{bound}, nil
}

func (v *valueResolver) apparentType(t ir.Type, read inference.ReadType) (ir.Type, error) {
	return types.ApparentType(t, func(key ir.ExpressionKey) (ir.TypeSet, bool) {
		if _, ok := v.files[key.Path].Values.TypeBounds[key]; !ok {
			return nil, false
		}
		return read(key), true
	}, v.graph.Values.Charge)
}

func (v *valueResolver) apparentReceiver(site ir.ExpressionKey, receiver ir.Type, read inference.ReadType) (ir.Type, error) {
	t, err := v.apparentType(receiver, read)
	if err != nil || t.Compound == nil || t.Compound == receiver.Compound || len(v.graph.Conditions[site.Path]) == 0 {
		return t, err
	}
	return v.narrow(site, t)
}
