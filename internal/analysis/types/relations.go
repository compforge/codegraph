package types

import (
	"maps"
	"slices"

	"github.com/compforge/codegraph/internal/ir"
)

type assignability uint8

const (
	undetermined assignability = iota
	dependent
	assignable
	incompatible
)

// Type-level assignability checks the entire declared field. A runtime
// test can narrow one value of a wider field.
func (e *Evaluation) assignableTo(source, target ir.Type) (assignability, error) {
	if err := e.Charge(1); err != nil {
		return undetermined, err
	}
	if source.IsNever() {
		return assignable, nil
	}
	if source.Parameter.Valid() || target.Parameter.Valid() || source.Expression != nil || target.Expression != nil {
		return dependent, nil
	}
	if source.Nullable || len(source.Layers) != 0 || len(source.Filters) != 0 {
		return undetermined, nil
	}
	if source.Compound != nil && source.Compound.Kind == ir.Union {
		return compareParts(source.Compound.Parts, incompatible, func(part ir.Type) (assignability, error) {
			return e.assignableTo(part, target)
		})
	}
	if target.IsNever() {
		return incompatible, nil
	}
	if target.Nullable || len(target.Layers) != 0 || len(target.Filters) != 0 {
		return undetermined, nil
	}
	if target.Compound != nil {
		if target.Compound.Kind != ir.Union || target.Presence != ir.DeclaredPresence {
			return undetermined, nil
		}
		return compareParts(target.Compound.Parts, assignable, func(part ir.Type) (assignability, error) {
			return e.assignableTo(source, part)
		})
	}
	if target.Intrinsic != "" {
		return e.scalar(source, target)
	}
	props, err := e.Properties(target)
	if err != nil || len(props) == 0 {
		return undetermined, err
	}
	if err := e.Charge(len(props)); err != nil {
		return undetermined, err
	}
	for _, key := range slices.Sorted(maps.Keys(props)) {
		required, err := e.requiredMember(source, key)
		// An optional target still constrains a field known to be present.
		// Missing or optional sources require additional presence rules.
		if required == incompatible && !target.Presence.Required(props[key]) {
			return undetermined, err
		}
		if err != nil || required != assignable {
			return required, err
		}
		left, err := e.Member(source, key)
		if err != nil || !left.Known() {
			return undetermined, err
		}
		right, err := e.Member(target, key)
		if err != nil || !right.Known() {
			return undetermined, err
		}
		match, err := e.scalar(left, right)
		if err != nil || match != assignable {
			return match, err
		}
	}
	return assignable, nil
}

func (e *Evaluation) requiredMember(t ir.Type, name string) (assignability, error) {
	if err := e.Charge(1); err != nil {
		return undetermined, err
	}
	if t.Parameter.Valid() || t.Expression != nil {
		return dependent, nil
	}
	if t.Compound != nil && t.Compound.Kind == ir.Intersection {
		return compareParts(t.Compound.Parts, assignable, func(part ir.Type) (assignability, error) {
			return e.requiredMember(part, name)
		})
	}
	props, err := e.Properties(t)
	if err != nil || props == nil {
		return undetermined, err
	}
	if required, ok := props[name]; ok && t.Presence.Required(required) {
		return assignable, nil
	}
	return incompatible, nil
}

func (e *Evaluation) scalar(source, target ir.Type) (assignability, error) {
	if err := e.Charge(1); err != nil {
		return undetermined, err
	}
	if source.Parameter.Valid() || target.Parameter.Valid() {
		return dependent, nil
	}
	if source.Nullable || target.Nullable || len(source.Layers) != 0 || len(target.Layers) != 0 {
		return undetermined, nil
	}
	if source.Compound != nil && source.Compound.Kind == ir.Union {
		return compareParts(source.Compound.Parts, incompatible, func(part ir.Type) (assignability, error) {
			return e.scalar(part, target)
		})
	}
	if target.Compound != nil && target.Compound.Kind == ir.Union {
		return compareParts(target.Compound.Parts, assignable, func(part ir.Type) (assignability, error) {
			return e.scalar(source, part)
		})
	}
	if source.Compound != nil && source.Compound.Kind == ir.Intersection {
		reduced, err := e.reduceIntersection(source)
		if err != nil || reduced.Compound != nil {
			return undetermined, err
		}
		source = reduced
	}
	if source.IsNever() {
		return assignable, nil
	}
	if !scalarType(source) || !scalarType(target) {
		return undetermined, nil
	}
	if source.Intrinsic == target.Intrinsic && (target.Literal == nil || source.Literal != nil && *source.Literal == *target.Literal) {
		return assignable, nil
	}
	return incompatible, nil
}

func scalarType(t ir.Type) bool {
	switch t.Intrinsic {
	case ir.Number, ir.String, ir.Boolean, ir.BigInt, ir.SymbolValue:
		return true
	}
	return t.Literal != nil
}

// One matching target suffices. Conversely, one incompatible alternative
// disproves assignment of a whole field. Unknowns decide neither case.
func compareParts(parts []ir.Type, decisive assignability, compare func(ir.Type) (assignability, error)) (assignability, error) {
	result := assignable
	if decisive == assignable {
		result = incompatible
	}
	for _, part := range parts {
		match, err := compare(part)
		if err != nil || match == decisive {
			return match, err
		}
		if match == undetermined || match == dependent && result != undetermined {
			result = match
		}
	}
	return result, nil
}
