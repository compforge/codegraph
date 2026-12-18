package module

import (
	"slices"

	"github.com/compforge/codegraph/internal/semantic"
)

// +spec=Apply tests at the receiver load, after its type has been inferred.
// A test constrains only the lexical root and member path that were compared.
// +link=component://docs/analysis.md#复合类型与候选集合
func (v *valueResolver) narrow(site semantic.ExpressionKey, t semantic.Type) (semantic.TypeSet, error) {
	flow := v.files[site.Path].Values
	root, path := flow.AccessPath(site.Span)
	// A sequence of exclusions may exhaust a multi-valued tag. Apply all
	// predicates on the same member together, in source order.
	groups := make(map[string][]semantic.Discriminant)
	var members []string
	for _, test := range v.graph.Narrowed[site.Path][root].Tests {
		if test.Path != path {
			continue
		}
		if groups[test.Member] == nil {
			members = append(members, test.Member)
		}
		groups[test.Member] = append(groups[test.Member], test)
	}
	for _, member := range members {
		next, err := v.restrict(t, groups[member])
		if err != nil {
			return nil, err
		}
		if next.Known() {
			t = next
		}
	}
	return semantic.TypeSet{t}, nil
}

// A missing proof keeps the branch. An empty result proves a contradiction.
func (v *valueResolver) restrict(t semantic.Type, tests []semantic.Discriminant) (semantic.Type, error) {
	member := tests[0].Member
	if len(t.Layers) != 0 || !t.AllowsMember(member) {
		return t, nil
	}
	if err := v.graph.Values.Charge(1); err != nil {
		return semantic.Type{}, err
	}
	if t.Compound == nil {
		matches, err := v.lookupMembers(t, member)
		if err != nil || len(matches) != 1 {
			return t, err
		}
		values, err := v.literalDomain(matches[0].Ref)
		if err != nil || len(values) == 0 {
			return t, err
		}
		for _, value := range values {
			if err := v.graph.Values.Charge(len(tests)); err != nil {
				return semantic.Type{}, err
			}
			excluded := slices.ContainsFunc(tests, func(test semantic.Discriminant) bool {
				if test.Exclude {
					return value == test.Value
				}
				return value != test.Value
			})
			if !excluded {
				return t, nil
			}
		}
		return semantic.Type{}, nil
	}
	var parts []semantic.Type
	for _, p := range t.Compound.Parts {
		part, err := v.restrict(p, tests)
		if err != nil {
			return semantic.Type{}, err
		}
		if part.Known() {
			parts = append(parts, part)
		} else if t.Compound.Kind == semantic.Intersection {
			return semantic.Type{}, nil
		}
	}
	if len(parts) == 0 {
		return semantic.Type{}, nil
	}
	out := parts[0]
	if len(parts) > 1 {
		out = compoundType(t.Compound.Kind, parts)
	}
	out.Filters = slices.Concat(t.Filters, out.Filters)
	out.Confidence = out.Confidence.Weaker(t.Confidence)
	return out, nil
}

// Only an unambiguous chain of type aliases can prove a closed domain.
func (v *valueResolver) literalDomain(ref semantic.Ref) ([]semantic.Literal, error) {
	seen := map[semantic.Ref]bool{}
	for !seen[ref] {
		f := v.files[ref.Path]
		if f.Values == nil {
			return nil, nil
		}
		domain := f.Values.LiteralDomains[f.Declarations[ref.Declaration].NameSpan]
		if domain.Alias == nil {
			return domain.Values, nil
		}
		seen[ref] = true
		if err := v.graph.Values.Charge(1); err != nil {
			return nil, err
		}
		a := domain.Alias
		if a.Qualifier == "" && f.Lexical.TypeParameterAt(a.Name, a.Input) {
			return nil, nil
		}
		binding, err := v.resolveName(f, a.Name, a.Qualifier, a.Input, typeDeclarations)
		if err != nil || len(binding.Targets) != 1 {
			return nil, err
		}
		ref = binding.Targets[0].Ref
		if !ref.IsDeclaration() || v.files[ref.Path].Declarations[ref.Declaration].Kind != "type_alias" {
			return nil, nil
		}
	}
	return nil, nil
}
