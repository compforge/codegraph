package types

import (
	"maps"
	"slices"

	"github.com/compforge/codegraph/internal/ir"
)

// +spec=Expand one factor at a time. Eliminate duplicates and impossible
// alternatives before crossing with the next factor. Charge comparisons
// and storage before growing the product, without multiplying cardinalities.
// +link=component://docs/analysis.md#类型归约
func (e *Evaluation) alternatives(t ir.Type) ([]ir.Type, error) {
	if t.Nullable || len(t.Layers) != 0 || len(t.Filters) != 0 || t.Presence != ir.DeclaredPresence {
		return nil, nil
	}
	if t.Compound == nil {
		return []ir.Type{t}, nil
	}
	if err := e.Charge(len(t.Compound.Parts)); err != nil {
		return nil, err
	}
	var out []ir.Type
	for i, part := range t.Compound.Parts {
		choices, err := e.alternatives(part)
		if err != nil || len(choices) == 0 {
			return nil, err
		}
		if i == 0 {
			out = choices
			continue
		}
		if t.Compound.Kind == ir.Union {
			for _, choice := range choices {
				out, err = e.include(out, choice)
				if err != nil {
					return nil, err
				}
			}
			continue
		}
		var product []ir.Type
		for _, left := range out {
			for _, right := range choices {
				combined, err := e.intersect(left, right)
				if err != nil {
					return nil, err
				}
				product, err = e.include(product, combined)
				if err != nil {
					return nil, err
				}
			}
		}
		out = product
		if len(out) == 0 {
			return []ir.Type{{Intrinsic: ir.Never, Confidence: t.Confidence}}, nil
		}
	}
	return out, nil
}

func (e *Evaluation) include(parts []ir.Type, t ir.Type) ([]ir.Type, error) {
	if t.IsNever() {
		return parts, nil
	}
	if err := e.Charge(1 + len(parts)); err != nil {
		return nil, err
	}
	for i, old := range parts {
		if old.SameType(t) {
			parts[i].Confidence = old.Confidence.Weaker(t.Confidence)
			return parts, nil
		}
	}
	return append(parts, t), nil
}

func (e *Evaluation) intersect(a, b ir.Type) (ir.Type, error) {
	if err := e.Charge(1); err != nil {
		return ir.Type{}, err
	}
	if a.SameType(b) {
		a.Confidence = a.Confidence.Weaker(b.Confidence)
		return a, nil
	}
	return e.reduceIntersection(Compose(ir.Intersection, []ir.Type{a, b}))
}

// A required discriminant must satisfy every constituent. Only immutable,
// complete literal domains can prove an intersection empty.
func (e *Evaluation) reduceIntersection(t ir.Type) (ir.Type, error) {
	if t.Compound == nil || t.Compound.Kind != ir.Intersection || len(t.Layers) > 0 || t.Nullable {
		return t, nil
	}
	var primitive ir.Type
	onlyScalars := true
	var objects []ir.Type
	if err := e.Charge(len(t.Compound.Parts)); err != nil {
		return ir.Type{}, err
	}
	stack := slices.Clone(t.Compound.Parts)
	empty := ir.Type{Intrinsic: ir.Never, Confidence: t.Confidence}
	for len(stack) > 0 {
		last := len(stack) - 1
		part := stack[last]
		stack = stack[:last]
		if len(part.Layers) > 0 || part.Nullable || len(part.Filters) > 0 || part.Presence != ir.DeclaredPresence {
			onlyScalars = false
			continue
		}
		if part.Compound != nil {
			if part.Compound.Kind == ir.Intersection {
				if err := e.Charge(len(part.Compound.Parts)); err != nil {
					return ir.Type{}, err
				}
				stack = append(stack, part.Compound.Parts...)
			} else {
				onlyScalars = false
			}
			continue
		}
		if scalarType(part) {
			if primitive.Known() && (primitive.Intrinsic != part.Intrinsic ||
				primitive.Literal != nil && part.Literal != nil && *primitive.Literal != *part.Literal) {
				return empty, nil
			}
			if !primitive.Known() || part.Literal != nil {
				primitive = part
			}
			continue
		}
		onlyScalars = false
		// Intersection reduction runs before a consumer asks for any
		// property. Only enumerate shapes available without walking bases.
		if e.Domain != nil && len(e.DirectProperties(part)) > 0 {
			objects = append(objects, part)
		}
	}
	if onlyScalars && primitive.Known() {
		return Wrap(primitive, modifiers(t), t.Confidence), nil
	}
	if len(objects) < 2 {
		return t, nil
	}
	return e.reduceDiscriminants(t, objects)
}

func (e *Evaluation) reduceDiscriminants(t ir.Type, objects []ir.Type) (ir.Type, error) {
	owners := map[string][]int{}
	for i, obj := range objects {
		props := e.DirectProperties(obj)
		if err := e.Charge(len(props)); err != nil {
			return ir.Type{}, err
		}
		for name, required := range props {
			if required {
				owners[name] = append(owners[name], i)
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(owners)) {
		if len(owners[name]) < 2 {
			continue
		}
		var common map[ir.Literal]bool
		for _, i := range owners[name] {
			domain, err := e.Domain(objects[i], name)
			if err != nil {
				return ir.Type{}, err
			}
			if len(domain) == 0 {
				continue
			}
			next := map[ir.Literal]bool{}
			for _, value := range domain {
				if common == nil || common[value] {
					next[value] = true
				}
			}
			if len(next) == 0 {
				return ir.Type{Intrinsic: ir.Never, Confidence: t.Confidence}, nil
			}
			common = next
		}
	}
	return t, nil
}
