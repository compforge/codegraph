package module

import (
	"maps"
	"slices"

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
	if mode == literalJoin && len(sites) > 1 {
		return v.commonRecord(result)
	}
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

// +spec=Only reduce fresh literals against an existing equivalent record.
// Independently written sibling literals keep their origins. Use detached
// syntax facts so a pending solver input cannot change the chosen origin.
// +link=component://docs/analysis.md#缺失属性与类型拓宽
func (v *valueResolver) commonRecord(t ir.Type) (ir.TypeSet, error) {
	if t.Compound == nil || t.Compound.Kind != ir.Union || t.Fresh || t.Nullable || len(t.Filters) != 0 || t.Presence != ir.DeclaredPresence {
		return ir.TypeSet{t}, nil
	}
	parts := t.Compound.Parts
	if err := v.graph.Values.Charge(len(parts)); err != nil {
		return nil, err
	}
	var shape map[string]ir.IntrinsicType
	if !slices.ContainsFunc(parts, func(part ir.Type) bool { return part.Fresh }) {
		return ir.TypeSet{t}, nil
	}
	for i, part := range parts {
		fields, err := v.scalarFields(part)
		if err != nil {
			return nil, err
		}
		if len(fields) == 0 || i > 0 && !maps.Equal(shape, fields) {
			return ir.TypeSet{t}, nil
		}
		shape = fields
	}
	first := parts[0]
	first.Layers = t.Layers
	first.Confidence = t.Confidence
	first.Fresh = t.Fresh
	return ir.TypeSet{first}, nil
}

func (v *valueResolver) scalarFields(t ir.Type) (map[string]ir.IntrinsicType, error) {
	at := t.Structural
	if at.Path == "" || t.Nullable || len(t.Layers) > 0 || len(t.Filters) > 0 || t.Presence != ir.DeclaredPresence {
		return nil, nil
	}
	f := v.files[at.Path]
	flow := f.Values
	fields := map[string]ir.IntrinsicType{}
	add := func(name string, site ir.Span) bool {
		x := flow.Values[site]
		if x.Op != ir.IntrinsicValue || x.Literal != nil || x.Nullable || x.Optional || len(x.Layers) > 0 || (x.Intrinsic != ir.Number && x.Intrinsic != ir.String) {
			return false
		}
		fields[name] = x.Intrinsic
		return true
	}
	if obj, ok := flow.Literals[at.Span]; ok {
		if len(obj.Spreads) != 0 || obj.Filter != nil {
			return nil, nil
		}
		if err := v.graph.Values.Charge(len(obj.Fields)); err != nil {
			return nil, err
		}
		for name, field := range obj.Fields {
			if field.Declaration >= 0 || !add(name, field.Value) {
				return nil, nil
			}
		}
	} else {
		props := flow.Properties[at.Span]
		if err := v.graph.Values.Charge(len(props)); err != nil {
			return nil, err
		}
		for name, required := range props {
			ids := flow.Objects[at.Span][name]
			if !required || len(ids) != 1 || !add(name, f.Declarations[ids[0]].NameSpan) {
				return nil, nil
			}
		}
	}
	return fields, nil
}
