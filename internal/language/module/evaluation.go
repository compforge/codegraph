package module

import (
	"github.com/compforge/codegraph/internal/analysis/inference"
	"github.com/compforge/codegraph/internal/analysis/types"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// Type-level member access shares lookup and substitution with a value
// read. It has no runtime selector and never publishes a read or call.
func (v *valueResolver) evaluate(t ir.Type, read inference.ReadType) (ir.Type, error) {
	if t.Expression == nil && t.Compound == nil {
		return t, nil
	}
	return v.evaluation(read).Resolve(t)
}

func (v *valueResolver) evaluation(read inference.ReadType) *types.Evaluation {
	return &types.Evaluation{
		Projection:       v.projection(read),
		Parameters:       func(t ir.Type) (types.ParameterList, error) { return v.parameterList(t, read) },
		Properties:       v.properties,
		DirectProperties: v.directProperties,
		DeclaredLayers:   v.declaredMemberLayers,
		Domain:           v.memberDomain,
		Apparent:         func(base ir.Type) (ir.Type, error) { return v.apparentType(base, read) },
		Member: func(base ir.Type, name string) (ir.Type, error) {
			selected, err := v.inference().Lookup(base, name, read)
			if err != nil {
				return ir.Type{}, err
			}
			return v.memberResult(selectUse(v.files, selected, pkg.UsesType), ir.ComputedType, ir.SourceLocation{}, read)
		},
	}
}

// +spec=Named and structural signatures expose the same fixed positions
// and optional rest type. Reading them does not demand the function result.
// +link=component://docs/analysis.md#形参位置与剩余参数
func (v *valueResolver) parameterList(t ir.Type, read inference.ReadType) (types.ParameterList, error) {
	var params types.ParameterList
	if len(t.Layers) != 0 || len(t.Filters) != 0 {
		return params, nil
	}
	if t.Intrinsic == ir.Callback {
		t.Intrinsic = ir.Tuple
		params.Fixed = t
		return params, nil
	}
	if site := t.Structural; site.Path != "" {
		f := v.files[site.Path]
		if _, ok := f.Values.Results[site.Span]; !ok {
			return params, nil
		}
		params.Fixed = ir.Type{Intrinsic: ir.Tuple, TypeReference: ir.TypeReference{Application: ir.SourceLocation{Path: site.Path, Span: site.Span}}, Confidence: t.Confidence}
		if expr, ok := f.Values.RestParameters[site.Span]; ok {
			rest, err := v.declared(f, expr, read)
			if err != nil {
				return params, err
			}
			params.Rest = &rest
		}
	} else {
		ref := t.Symbol.Anchor
		if !ref.IsDeclaration() || !v.files[ref.Path].Declarations[ref.Declaration].IsCallable() {
			return params, nil
		}
		sig, _, err := v.signature(ref, parameterTypes, read)
		if err != nil {
			return params, err
		}
		params.Fixed = ir.Type{Intrinsic: ir.Tuple, TypeReference: ir.TypeReference{Operands: sig.Parameters}, Confidence: t.Confidence}
		params.Rest = sig.Rest
	}
	params.Fixed.Bindings = t.Bindings
	return params, nil
}

func (v *valueResolver) signatureResult(t ir.Type, read inference.ReadType) (ir.Type, error) {
	if site := t.Structural; site.Path != "" {
		f := v.files[site.Path]
		result, ok := f.Values.Results[site.Span]
		if !ok {
			if _, inferred := v.graph.Flow[site.Path].Functions[site.Span]; !inferred {
				return ir.Type{}, nil
			}
			return v.readType(ir.ResultKey(site.Path, site.Span), read)
		}
		value, err := v.declared(f, result, read)
		if err != nil {
			return ir.Type{}, err
		}
		return v.instantiate(value, t.Bindings, read)
	}
	ref := t.Symbol.Anchor
	if !ref.IsDeclaration() || !v.files[ref.Path].Declarations[ref.Declaration].IsCallable() {
		return ir.Type{}, nil
	}
	return v.functionResult(ref, t.Bindings, read)
}
