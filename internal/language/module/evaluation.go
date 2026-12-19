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
		Projection: v.projection(read),
		Properties: v.properties,
		Domain:     v.memberDomain,
		Apparent:   func(base ir.Type) (ir.Type, error) { return v.apparentType(base, read) },
		Member: func(base ir.Type, name string) (ir.Type, error) {
			selected, err := v.inference().Lookup(base, name, read)
			if err != nil {
				return ir.Type{}, err
			}
			return v.memberResult(selectUse(v.files, selected, pkg.UsesType), ir.ComputedType, ir.SourceLocation{}, read)
		},
	}
}

// +spec=Projecting a signature keeps unknown parameter positions and reads
// an inferred return only when the result is demanded.
// +link=component://docs/analysis.md#类型求值
func (v *valueResolver) signatureProjection(t ir.Type, op ir.TypeOperator, read inference.ReadType) (ir.Type, error) {
	if site := t.Structural; site.Path != "" {
		f := v.files[site.Path]
		result, ok := f.Values.Results[site.Span]
		if !ok {
			return ir.Type{}, nil
		}
		if op == ir.ParameterTypes {
			return ir.Type{Intrinsic: ir.Tuple, TypeReference: ir.TypeReference{Application: ir.SourceLocation{Path: site.Path, Span: site.Span}}, Bindings: t.Bindings, Confidence: t.Confidence}, nil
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
	sig := v.graph.Signatures[ref]
	if op == ir.ParameterTypes {
		if err := v.graph.Values.Charge(len(sig.Parameters)); err != nil {
			return ir.Type{}, err
		}
		tuple := types.TupleOf(sig.Parameters...)
		tuple.Bindings = t.Bindings
		return tuple, nil
	}
	return v.functionResult(ref, t.Bindings, read)
}
