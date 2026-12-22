package types

import (
	"slices"

	"github.com/compforge/codegraph/internal/ir"
)

// Rebuilding a type after substitution, projection or bound lookup must
// retain the same outer modifiers as the original annotation.
func wrap(t, outer ir.Type, confidence ir.Confidence) ir.Type {
	// Filtering the container itself says nothing about its elements.
	if (len(outer.Filters) != 0 || outer.Presence != ir.DeclaredPresence) && len(t.Layers) != 0 {
		return ir.Type{}
	}
	if outer.Presence != ir.DeclaredPresence {
		t.Presence = outer.Presence
	}
	t.Nullable = t.Nullable || outer.Nullable
	t.Filters = slices.Concat(outer.Filters, t.Filters)
	t.Layers = slices.Concat(outer.Layers, t.Layers)
	t.Confidence = t.Confidence.Weaker(confidence)
	return t
}

// Take ownership of the newly resolved parts. Common array and promise
// layers are consumed before looking up a member on the element or result.
func Compose(kind ir.CompositionKind, parts []ir.Type) ir.Type {
	confidence := ir.Constrained
	// Only bare top and bottom take part in these identities. In
	// particular, unknown[] and never[] still describe actual arrays.
	top := slices.ContainsFunc(parts, ir.Type.IsUnknown)
	bottom := slices.ContainsFunc(parts, ir.Type.IsNever)
	if top || bottom {
		for _, part := range parts {
			confidence = confidence.Weaker(part.Confidence)
		}
		if top && kind == ir.Union {
			return ir.Type{Intrinsic: ir.Unknown, Confidence: confidence}
		}
		if bottom && kind == ir.Intersection {
			return ir.Type{Intrinsic: ir.Never, Confidence: confidence}
		}
		identity := ir.Never
		if kind == ir.Intersection {
			identity = ir.Unknown
		}
		parts = slices.DeleteFunc(parts, func(t ir.Type) bool { return t.IsNever() || t.IsUnknown() })
		switch len(parts) {
		case 0:
			return ir.Type{Intrinsic: identity, Confidence: confidence}
		case 1:
			parts[0].Confidence = confidence
			return parts[0]
		}
	}
	fresh := kind == ir.Union
	common := parts[0].Layers
	for _, part := range parts {
		confidence = confidence.Weaker(part.Confidence)
		fresh = fresh && part.Fresh && len(part.Layers) == 0
		n := 0
		for n < len(common) && n < len(part.Layers) && common[n] == part.Layers[n] {
			n++
		}
		common = common[:n]
	}
	for i := range parts {
		parts[i].Layers = parts[i].Layers[len(common):]
	}
	return ir.Type{Fresh: fresh, Compound: &ir.Composition[ir.Type]{Kind: kind, Parts: parts}, Layers: common, Confidence: confidence}
}

func ArrayOf(t ir.Type) ir.Type {
	t.Layers = append([]ir.TypeLayer{ir.ArrayLayer}, t.Layers...)
	return t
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
