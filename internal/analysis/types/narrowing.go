package types

import (
	"context"
	"slices"
	"strings"

	"github.com/compforge/codegraph/internal/ir"
)

// NarrowInstances can prove an instance before receiver inference. Member
// predicates wait for a complete receiver at the load being evaluated.
// +link=component://docs/analysis.md#控制流与类型收窄
func NarrowInstances(ctx context.Context, g *ir.Graph, paths []string, _ int) error {
	for _, path := range paths {
		var instances map[ir.Span]ir.Type
		for site, cond := range g.Conditions[path] {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := g.Values.Charge(len(cond)); err != nil {
				return err
			}
			for _, p := range cond {
				if p.Kind != ir.InstanceOf || !p.Positive {
					continue
				}
				instance := *p.Class
				instance.Layers = nil
				instance.Confidence = instance.Confidence.Weaker(ir.Constrained)
				if instances == nil {
					instances = make(map[ir.Span]ir.Type)
				}
				instances[site] = instance
			}
		}
		if len(instances) > 0 {
			g.Narrowed[path] = instances
		}
	}
	return ctx.Err()
}

// Refinement evaluates member predicates using the language's bound facts.
type Refinement struct {
	Values     *ir.ValueGraph
	Domain     func(ir.Type, string) ([]ir.Literal, error)
	Properties func(ir.Type) map[string]bool
}

// Apply narrows only the tested path, leaving the declaration unchanged.
func (r Refinement) Apply(t ir.Type, path string, cond ir.FlowCondition) (ir.Type, error) {
	if len(cond) == 0 {
		return t, nil
	}
	if err := r.Values.Charge(len(cond)); err != nil {
		return ir.Type{}, err
	}
	if t.IsUnknown() {
		array := false
		for _, p := range cond {
			if p.Kind == ir.ArrayCheck && p.Path == path {
				if !p.Positive {
					return t, nil
				}
				array = true
			}
		}
		if array {
			t.Confidence = t.Confidence.Weaker(ir.Constrained)
			return ArrayOf(t), nil
		}
		return t, nil
	}
	// Presence and value constrain different things. Exclusions on the
	// same value must be considered together, even across intervening tests.
	type key struct {
		member   string
		presence bool
	}
	groups := map[key][]ir.Predicate{}
	var order []key
	allowed := ir.AnyNullability
	for _, p := range cond {
		if p.Kind == ir.NullishCheck && p.Path == path {
			allowed &= p.Nullability
			continue
		}
		// A successful chain cannot have short-circuited on an ancestor.
		// A comparison that still accepts undefined gives no such proof.
		defined := p.Kind == ir.NullishCheck && p.Nullability&ir.MayBeUndefined == 0
		matched := p.Kind == ir.LiteralMatch && p.Positive
		if (defined || matched) && (path == "" || p.Path == path || strings.HasPrefix(p.Path, path+".")) {
			allowed &= ir.MayBePresent
		}
		if p.Path != path || p.Member == "" {
			continue
		}
		k := key{p.Member, p.Kind == ir.PropertyPresence}
		if groups[k] == nil {
			order = append(order, k)
		}
		groups[k] = append(groups[k], p)
	}
	if allowed != ir.AnyNullability {
		projection := Projection{Charge: r.Values.Charge}
		next, err := projection.restrictNullability(t, allowed)
		if err != nil {
			return ir.Type{}, err
		}
		t = next
	}
	for _, k := range order {
		tests := groups[k]
		// Duplicate predicates were eliminated by flow analysis. Opposite
		// polarities cannot establish a unique target on a contradictory path.
		if k.presence && len(tests) > 1 {
			continue
		}
		// An unknown shape alone cannot establish that the property
		// discriminates any of the alternatives.
		if k.presence && tests[0].Positive {
			known, err := r.declares(t, k.member)
			if err != nil {
				return ir.Type{}, err
			}
			if !known {
				continue
			}
		}
		next, err := r.restrict(t, tests, ir.DeclaredPresence)
		if err != nil {
			return ir.Type{}, err
		}
		if next.Known() {
			t = next
		}
	}
	return t, nil
}

func (r Refinement) declares(t ir.Type, member string) (bool, error) {
	if err := r.Values.Charge(1); err != nil {
		return false, err
	}
	if len(t.Layers) != 0 || !t.AllowsMember(member) {
		return false, nil
	}
	if t.Compound == nil {
		_, declared := r.Properties(t)[member]
		return declared, nil
	}
	for _, part := range t.Compound.Parts {
		if ok, err := r.declares(part, member); err != nil || ok {
			return ok, err
		}
	}
	return false, nil
}

// A missing proof keeps the branch. An empty result proves a contradiction.
func (r Refinement) restrict(t ir.Type, tests []ir.Predicate, presence ir.PresenceMode) (ir.Type, error) {
	first := tests[0]
	if len(t.Layers) != 0 || !t.AllowsMember(first.Member) {
		return t, nil
	}
	if err := r.Values.Charge(1); err != nil {
		return ir.Type{}, err
	}
	if presence == ir.DeclaredPresence {
		presence = t.Presence
	}
	if t.Compound == nil {
		t.Presence = presence
		possible, err := r.matches(t, tests)
		if err != nil || !possible {
			return ir.Type{}, err
		}
		return t, nil
	}
	// A property on an intersection can be supplied by any constituent.
	// Only narrow that supplier when no other part could provide it.
	anyPart := t.Compound.Kind == ir.Intersection && first.Kind == ir.PropertyPresence && first.Positive
	var parts []ir.Type
	supplier := -1
	for i, p := range t.Compound.Parts {
		part, err := r.restrict(p, tests, presence)
		if err != nil {
			return ir.Type{}, err
		}
		if part.Known() {
			if anyPart && supplier >= 0 {
				return t, nil
			}
			supplier = i
			parts = append(parts, part)
		} else if t.Compound.Kind == ir.Intersection && !anyPart {
			return ir.Type{}, nil
		}
	}
	if len(parts) == 0 {
		return ir.Type{}, nil
	}
	if anyPart {
		only := parts[0]
		parts = slices.Clone(t.Compound.Parts)
		parts[supplier] = only
	}
	out := parts[0]
	if len(parts) > 1 {
		out = Compose(t.Compound.Kind, parts)
	}
	if presence != ir.DeclaredPresence {
		out.Presence = presence
	}
	out.Nullable = t.Nullable || out.Nullable
	out.Filters = slices.Concat(t.Filters, out.Filters)
	out.Confidence = out.Confidence.Weaker(t.Confidence)
	return out, nil
}

func (r Refinement) matches(t ir.Type, tests []ir.Predicate) (bool, error) {
	first := tests[0]
	if first.Kind == ir.PropertyPresence {
		props := r.Properties(t)
		if props == nil {
			return true, nil
		}
		required, declared := props[first.Member]
		if first.Positive {
			return declared, nil
		}
		return !declared || !t.Presence.Required(required), nil
	}
	if t.Presence == ir.OptionalMembers {
		return true, nil
	}
	domain, err := r.Domain(t, first.Member)
	if err != nil || len(domain) == 0 {
		return true, err
	}
	for _, value := range domain {
		if err := r.Values.Charge(len(tests)); err != nil {
			return false, err
		}
		if !slices.ContainsFunc(tests, func(p ir.Predicate) bool { return excludes(p, value) }) {
			return true, nil
		}
	}
	return false, nil
}

func excludes(p ir.Predicate, value ir.Literal) bool {
	switch p.Kind {
	case ir.LiteralMatch:
		_, matches := p.Values[value]
		return matches != p.Positive
	case ir.Truthiness:
		return value.Kind == "boolean" && (value.Value == "true") != p.Positive
	}
	return false
}

// +spec=Every alternative must be a literal. Partial knowledge cannot
// exclude an otherwise possible branch.
// +link=component://docs/analysis.md#控制流与类型收窄
func LiteralDomain(t ir.Type, charge func(int) error) ([]ir.Literal, error) {
	var domain []ir.Literal
	stack := []ir.Type{t}
	for len(stack) > 0 {
		last := len(stack) - 1
		current := stack[last]
		stack = stack[:last]
		if err := charge(1); err != nil {
			return nil, err
		}
		if current.Nullable || len(current.Layers) != 0 || len(current.Filters) != 0 {
			return nil, nil
		}
		switch {
		case current.Literal != nil:
			domain = append(domain, *current.Literal)
		case current.Compound != nil && current.Compound.Kind == ir.Union:
			stack = append(stack, current.Compound.Parts...)
		default:
			return nil, nil
		}
	}
	return domain, nil
}
