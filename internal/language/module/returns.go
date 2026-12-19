package module

import (
	"github.com/compforge/codegraph/internal/analysis/inference"
	"github.com/compforge/codegraph/internal/analysis/types"
	"github.com/compforge/codegraph/internal/ir"
)

// Freshness belongs to an operand of this join. An alias or a function
// result can carry an already widened union, but cannot introduce new keys.
func (v *valueResolver) joinOperand(path string, at ir.Span, t ir.Type) ir.Type {
	if t.Structural.Path == "" {
		return t
	}
	t.Fresh = false
	if t.Structural.Path != path || len(t.Layers) != 0 {
		return t
	}
	flow := v.files[path].Values
	if expr := flow.Values[at]; expr.Op == ir.AliasValue {
		at = expr.Input
	}
	if at == t.Structural.Span {
		obj, literal := v.objectLiteral(t.Structural)
		t.Fresh = literal && obj.Filter == nil && len(obj.Spreads) == 0
	}
	return t
}

type valueJoin uint8

const (
	flowJoin    valueJoin = iota // Already bound values at a control-flow merge.
	literalJoin                  // Conditional expressions and unannotated return operands.
	asyncJoin                    // Adopt promises before joining the return operands.
)

// +spec=All value-producing alternatives must resolve before publishing a
// single receiver. A recursive dependency without a proof stays unknown.
// +link=component://docs/analysis.md#函数摘要
func (v *valueResolver) joinValueTypes(path string, sites []ir.Span, mode valueJoin, read inference.ReadType) (ir.TypeSet, error) {
	if err := v.graph.Values.Charge(len(sites)); err != nil {
		return nil, err
	}
	var parts []ir.Type
	for _, site := range sites {
		types := read(ir.ExpressionKey{Path: path, Span: site})
		if len(types) != 1 {
			continue
		}
		t := types[0]
		if mode != flowJoin && len(sites) > 1 {
			t = v.joinOperand(path, site, t)
		}
		if mode == asyncJoin {
			var err error
			t, err = v.asyncResult(t)
			if err != nil {
				return nil, err
			}
		}
		parts = append(parts, t)
	}
	if len(parts) == 0 || len(parts) != len(sites) {
		return nil, nil
	}
	result := types.Join(parts)
	if mode == asyncJoin {
		result.Layers = append([]ir.TypeLayer{ir.PromiseLayer}, result.Layers...)
	}
	return ir.TypeSet{result}, nil
}

// Promise adoption distributes over unions, including a single return of
// a conditional expression. An array of promises still returns an array.
func (v *valueResolver) asyncResult(t ir.Type) (ir.Type, error) {
	for wrappedBy(t, ir.PromiseLayer) {
		t.Layers = t.Layers[1:]
	}
	if len(t.Layers) != 0 || len(t.Filters) != 0 || t.Compound == nil || t.Compound.Kind != ir.Union {
		return t, nil
	}
	if err := v.graph.Values.Charge(len(t.Compound.Parts)); err != nil {
		return ir.Type{}, err
	}
	parts := make([]ir.Type, 0, len(t.Compound.Parts))
	for _, p := range t.Compound.Parts {
		part, err := v.asyncResult(p)
		if err != nil {
			return ir.Type{}, err
		}
		parts = append(parts, part)
	}
	result := types.Join(parts)
	result.Confidence = result.Confidence.Weaker(t.Confidence)
	return result, nil
}
