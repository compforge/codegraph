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

// +spec=Remove only proven nullish alternatives. A wrapper protects its
// contents, and an unresolved operand must remain unresolved.
// +link=component://docs/analysis.md#对象字面量
func (p Projection) NonNullable(t ir.Type) (ir.Type, error) {
	return p.restrictRuntime(t, ir.MayBePresent)
}

// +spec=Classify the outer value only. A test on an array must never
// discard alternatives from its element or manufacture a member scope.
// +link=component://docs/analysis.md#运行时类型检查
func (p Projection) restrictRuntime(t ir.Type, allowed ir.RuntimeKinds) (ir.Type, error) {
	if !t.Known() || allowed == ir.AnyRuntimeKind || t.IsNever() {
		return t, nil
	}
	if allowed == 0 {
		return ir.Type{Intrinsic: ir.Never, Confidence: t.Confidence}, nil
	}
	if allowed&ir.Nullish == 0 {
		t.Nullable = false
	}
	if isUnion(t) {
		result, err := p.projectUnion(t, func(part ir.Type) (ir.Type, error) { return p.restrictRuntime(part, allowed) })
		if err != nil || !result.Known() {
			return ir.Type{}, err
		}
		if !result.IsNever() {
			return Wrap(result, modifiers(t), t.Confidence), nil
		}
	} else if t.IsUnknown() || p.Library.IsDynamic(t) {
		// Only an exact category supplies a new shape. An exclusion
		// cannot identify an unknown object or its element type.
		t.Confidence = t.Confidence.Weaker(ir.Constrained)
		switch allowed {
		case ir.MayBeArray:
			return ArrayOf(t), nil
		case ir.MayBeString:
			t.Intrinsic = ir.String
		case ir.MayBeNumber:
			t.Intrinsic = ir.Number
		case ir.MayBeBoolean:
			t.Intrinsic = ir.Boolean
		case ir.MayBeBigInt:
			t.Intrinsic = ir.BigInt
		case ir.MayBeSymbol:
			t.Intrinsic = ir.SymbolValue
		case ir.MayBeNull:
			t.Intrinsic = ir.Null
		case ir.MayBeUndefined:
			t.Intrinsic = ir.Undefined
		}
		return t, nil
	} else if p.runtimeKinds(t)&allowed != 0 {
		return t, nil
	}
	// A nullable annotation groups both absent values. Preserve only
	// allowed absences when the non-nullish alternative was excluded.
	if t.Nullable {
		var parts []ir.Type
		if allowed&ir.MayBeNull != 0 {
			parts = append(parts, ir.Type{Intrinsic: ir.Null, Confidence: t.Confidence})
		}
		if allowed&ir.MayBeUndefined != 0 {
			parts = append(parts, ir.Type{Intrinsic: ir.Undefined, Confidence: t.Confidence})
		}
		return Join(parts), nil
	}
	return ir.Type{Intrinsic: ir.Never, Confidence: t.Confidence}, nil
}

func (p Projection) runtimeKinds(t ir.Type) ir.RuntimeKinds {
	if len(t.Layers) > 0 {
		switch t.Layers[0] {
		case ir.ArrayLayer:
			return ir.MayBeArray
		case ir.PromiseLayer:
			return ir.MayBeObject
		case ir.ClassValueLayer:
			return ir.MayBeFunction
		default:
			return ir.MayBePresent
		}
	}
	switch t.Intrinsic {
	case ir.Null:
		return ir.MayBeNull
	case ir.Undefined:
		return ir.MayBeUndefined
	case ir.Number:
		return ir.MayBeNumber
	case ir.String:
		return ir.MayBeString
	case ir.Boolean:
		return ir.MayBeBoolean
	case ir.BigInt:
		return ir.MayBeBigInt
	case ir.SymbolValue:
		return ir.MayBeSymbol
	case ir.Tuple, ir.EmptyArray:
		return ir.MayBeArray
	case ir.Callback:
		return ir.MayBeFunction
	}
	if p.Runtime != nil {
		return p.Runtime(t)
	}
	return ir.MayBePresent
}

func ArrayOf(t ir.Type) ir.Type {
	t.Layers = append([]ir.TypeLayer{ir.ArrayLayer}, t.Layers...)
	return t
}

// Flatten consumes one layer per step. Stop when no alternative changes,
// even when the written depth is much larger than the input's nesting.
func (p Projection) Flatten(array ir.Type, depth int) (ir.Type, error) {
	for depth > 0 && !emptyArray(array) {
		if err := p.Charge(1); err != nil {
			return ir.Type{}, err
		}
		next, err := p.flattenElement(ArrayElement(array))
		if err != nil || !next.Known() || array.SameType(next) {
			return next, err
		}
		array = next
		depth--
	}
	return array, nil
}

// +spec=Flatten exactly one array layer per alternative. A promise is a
// scalar here, even if it will eventually resolve to an array.
// +link=component://docs/analysis.md#回调返回类型
func (p Projection) flattenElement(t ir.Type) (ir.Type, error) {
	if !t.Known() {
		return ir.Type{}, nil
	}
	if emptyArray(t) || len(t.Layers) > 0 && t.Layers[0] == ir.ArrayLayer {
		return t, nil
	}
	if len(t.Layers) == 0 && t.Intrinsic == ir.Tuple {
		if p.tupleWidth(t, 0) == 0 {
			return ir.Type{Intrinsic: ir.EmptyArray, Confidence: t.Confidence}, nil
		}
		item, err := p.Yield(t, ir.SyncIteration)
		if err != nil || !item.Known() {
			return ir.Type{}, err
		}
		return ArrayOf(item), nil
	}
	if !isUnion(t) {
		return ArrayOf(t), nil
	}
	if err := p.Charge(len(t.Compound.Parts)); err != nil {
		return ir.Type{}, err
	}
	parts := make([]ir.Type, 0, len(t.Compound.Parts))
	for _, part := range t.Compound.Parts {
		mapped, err := p.flattenElement(part)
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
