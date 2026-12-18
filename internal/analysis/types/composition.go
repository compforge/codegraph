package types

import (
	"slices"

	"github.com/compforge/codegraph/internal/ir"
)

func Wrap(t ir.Type, expr ir.ValueExpr, confidence ir.Confidence) ir.Type {
	// Filtering the container itself says nothing about its elements.
	if len(expr.Filters) != 0 && len(t.Layers) != 0 {
		return ir.Type{}
	}
	t.Filters = slices.Concat(expr.Filters, t.Filters)
	t.Layers = slices.Concat(expr.Layers, t.Layers)
	t.Confidence = t.Confidence.Weaker(confidence)
	return t
}

// Take ownership of the newly resolved parts. Common array and promise
// layers are consumed before looking up a member on the element or result.
func Compose(kind ir.CompositionKind, parts []ir.Type) ir.Type {
	confidence := ir.Constrained
	common := parts[0].Layers
	for _, part := range parts {
		confidence = confidence.Weaker(part.Confidence)
		n := 0
		for n < len(common) && n < len(part.Layers) && common[n] == part.Layers[n] {
			n++
		}
		common = common[:n]
	}
	for i := range parts {
		parts[i].Layers = parts[i].Layers[len(common):]
	}
	return ir.Type{Compound: &ir.Composition[ir.Type]{Kind: kind, Parts: parts}, Layers: common, Confidence: confidence}
}
