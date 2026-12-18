package module

import "github.com/compforge/codegraph/internal/semantic"

// +spec=All value-producing alternatives must resolve before publishing a
// single receiver. A recursive dependency without a proof stays unknown.
// +link=component://docs/analysis.md#函数摘要
func (v *valueResolver) joinValueTypes(path string, sites []semantic.Span, async bool, read semantic.ReadType) (semantic.TypeSet, error) {
	if err := v.graph.Values.Charge(len(sites)); err != nil {
		return nil, err
	}
	var parts []semantic.Type
	for _, site := range sites {
		types := read(semantic.ExpressionKey{Path: path, Span: site})
		if len(types) != 1 {
			continue
		}
		t := types[0]
		if async {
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
	result := joinAlternatives(parts)
	if async {
		result.Layers = append([]semantic.TypeLayer{semantic.PromiseLayer}, result.Layers...)
	}
	result.Confidence = result.Confidence.Weaker(semantic.Constrained)
	return semantic.TypeSet{result}, nil
}

// Promise adoption distributes over unions, including a single return of
// a conditional expression. An array of promises still returns an array.
func (v *valueResolver) asyncResult(t semantic.Type) (semantic.Type, error) {
	for wrappedBy(t, semantic.PromiseLayer) {
		t.Layers = t.Layers[1:]
	}
	if len(t.Layers) != 0 || len(t.Filters) != 0 || t.Compound == nil || t.Compound.Kind != semantic.Union {
		return t, nil
	}
	if err := v.graph.Values.Charge(len(t.Compound.Parts)); err != nil {
		return semantic.Type{}, err
	}
	parts := make([]semantic.Type, 0, len(t.Compound.Parts))
	for _, p := range t.Compound.Parts {
		part, err := v.asyncResult(p)
		if err != nil {
			return semantic.Type{}, err
		}
		parts = append(parts, part)
	}
	result := joinAlternatives(parts)
	result.Confidence = result.Confidence.Weaker(t.Confidence)
	return result, nil
}

func joinAlternatives(parts []semantic.Type) semantic.Type {
	result := parts[0]
	for _, part := range parts[1:] {
		if !result.SameType(part) {
			return compoundType(semantic.Union, parts)
		}
		result.Confidence = result.Confidence.Weaker(part.Confidence)
	}
	return result
}
