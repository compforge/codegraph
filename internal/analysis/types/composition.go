package types

import (
	"slices"

	"github.com/compforge/codegraph/internal/ir"
)

// Rebuilding a type after substitution, projection or bound lookup must
// retain the same outer modifiers as the original annotation.
func modifiers(t ir.Type) ir.ValueExpr {
	return ir.ValueExpr{Nullable: t.Nullable, Layers: t.Layers, MemberRules: t.MemberRules}
}

func Wrap(t ir.Type, expr ir.ValueExpr, confidence ir.Confidence) ir.Type {
	// Filtering the container itself says nothing about its elements.
	if (len(expr.Filters) != 0 || expr.Presence != ir.DeclaredPresence) && len(t.Layers) != 0 {
		return ir.Type{}
	}
	if expr.Presence != ir.DeclaredPresence {
		t.Presence = expr.Presence
	}
	t.Nullable = t.Nullable || expr.Nullable
	t.Filters = slices.Concat(expr.Filters, t.Filters)
	t.Layers = slices.Concat(expr.Layers, t.Layers)
	t.Confidence = t.Confidence.Weaker(confidence)
	return t
}

// Take ownership of the newly resolved parts. Common array and promise
// layers are consumed before looking up a member on the element or result.
func Compose(kind ir.CompositionKind, parts []ir.Type) ir.Type {
	confidence := ir.Constrained
	if slices.ContainsFunc(parts, ir.Type.IsNever) {
		for _, part := range parts {
			confidence = confidence.Weaker(part.Confidence)
		}
		if kind == ir.Intersection {
			return ir.Type{Intrinsic: ir.Never, Confidence: confidence}
		}
		parts = slices.DeleteFunc(parts, ir.Type.IsNever)
		switch len(parts) {
		case 0:
			return ir.Type{Intrinsic: ir.Never, Confidence: confidence}
		case 1:
			parts[0].Confidence = confidence
			return parts[0]
		}
	}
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

// ArrayLiteral consumes one type per operand, ignoring only proven empty
// spreads. All other spreads must have an element type.
func (p Projection) ArrayLiteral(elements []ir.ArrayElement, operands []ir.Type) (ir.Type, error) {
	confidence := ir.Constrained
	parts := operands[:0]
	for i, t := range operands {
		if elements[i].Spread {
			if emptyArray(t) {
				confidence = confidence.Weaker(t.Confidence)
				continue
			}
			var err error
			t, err = p.Yield(t, ir.SyncIteration)
			if err != nil || !t.Known() {
				return ir.Type{}, err
			}
		}
		parts = append(parts, t)
	}
	if len(parts) == 0 {
		return ir.Type{Intrinsic: ir.EmptyArray, Confidence: confidence}, nil
	}
	t := Join(parts)
	if !t.Known() {
		return ir.Type{}, nil
	}
	t.Confidence = t.Confidence.Weaker(confidence)
	return ArrayOf(t), nil
}

func ArrayOf(t ir.Type) ir.Type {
	t.Layers = append([]ir.TypeLayer{ir.ArrayLayer}, t.Layers...)
	return t
}

// +spec=Flatten exactly one array layer per alternative. A promise is a
// scalar here, even if it will eventually resolve to an array.
// +link=component://docs/analysis.md#回调返回类型
func FlatMapResult(t ir.Type, charge func(int) error) (ir.Type, error) {
	if !t.Known() {
		return ir.Type{}, nil
	}
	if emptyArray(t) || len(t.Layers) > 0 && t.Layers[0] == ir.ArrayLayer {
		return t, nil
	}
	if len(t.Layers) != 0 || t.Compound == nil || t.Compound.Kind != ir.Union {
		return ArrayOf(t), nil
	}
	if err := charge(len(t.Compound.Parts)); err != nil {
		return ir.Type{}, err
	}
	parts := make([]ir.Type, 0, len(t.Compound.Parts))
	for _, part := range t.Compound.Parts {
		mapped, err := FlatMapResult(part, charge)
		if err != nil || !mapped.Known() {
			return ir.Type{}, err
		}
		parts = append(parts, mapped)
	}
	result := Join(parts)
	result.Confidence = result.Confidence.Weaker(t.Confidence)
	return result, nil
}

// +spec=Join consumes resolved alternatives. An empty literal contributes
// no element when all other branches are arrays. An unknown branch still
// blocks inference, and a non-array branch remains part of the union.
// +link=component://docs/analysis.md#数组元素类型
func Join(parts []ir.Type) ir.Type {
	if len(parts) == 0 {
		return ir.Type{}
	}
	confidence := ir.Constrained
	arrays := true
	for _, t := range parts {
		if !t.Known() {
			return ir.Type{}
		}
		confidence = confidence.Weaker(t.Confidence)
		if !t.IsNever() && !emptyArray(t) && (len(t.Layers) == 0 || t.Layers[0] != ir.ArrayLayer) {
			arrays = false
		}
	}
	parts = slices.DeleteFunc(parts, ir.Type.IsNever)
	if len(parts) == 0 {
		return ir.Type{Intrinsic: ir.Never, Confidence: confidence}
	}
	if arrays {
		parts = slices.DeleteFunc(parts, emptyArray)
		if len(parts) == 0 {
			return ir.Type{Intrinsic: ir.EmptyArray, Confidence: confidence}
		}
	}
	result := parts[0]
	for _, t := range parts[1:] {
		if !result.SameType(t) {
			result = Compose(ir.Union, parts)
			break
		}
	}
	result.Confidence = confidence
	return result
}

func emptyArray(t ir.Type) bool {
	return t.Intrinsic == ir.EmptyArray && len(t.Layers) == 0
}
