package types

import (
	"context"
	"slices"
	"strings"

	"github.com/compforge/codegraph/internal/ir"
)

// NarrowReceivers can prove a type before receiver inference. Member
// predicates wait for a complete receiver at the load being evaluated.
// +link=component://docs/analysis.md#控制流与类型收窄
func NarrowReceivers(ctx context.Context, g *ir.Graph, paths []string, _ int) error {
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
				if !p.Positive || p.Target == nil {
					continue
				}
				// A validator may accept a less specific shape than the
				// actual value. Wait for independent sources before refining.
				if p.Kind == ir.Assertion && hasReceiverSource(g, ir.SourceLocation{Path: path, Span: site}) {
					continue
				}
				instance := *p.Target
				if p.Kind == ir.InstanceOf {
					if instance.Intrinsic != "" && hasReceiverSource(g, ir.SourceLocation{Path: path, Span: site}) {
						continue
					}
					instance.Layers = nil
				}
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

// +spec=A builtin class test can supply a missing receiver, but cannot
// replace a more specific subclass or a value still awaiting inference.
// +link=component://docs/analysis.md#控制流与类型收窄
func hasReceiverSource(g *ir.Graph, at ir.SourceLocation) bool {
	decl := g.Names[at].ValueSite
	flow := g.Scope.Files[decl.Path].Values
	if flow.HasOperand(decl.Span) {
		expr := flow.Values[decl.Span]
		return expr.Intrinsic != ir.Unknown || len(expr.Layers) != 0
	}
	return len(g.ValueSources(at)) != 0
}

// Refinement evaluates member predicates using the language's bound facts.
type Refinement struct {
	Library    ir.Library
	Values     *ir.ValueGraph
	Runtime    func(ir.Type) ir.RuntimeKinds
	Domain     func(ir.Type, string) ([]ir.Literal, error)
	Properties func(ir.Type) (map[string]bool, error)
}

// Apply narrows only the tested path, leaving the declaration unchanged.
func (r Refinement) Apply(t ir.Type, path string, cond ir.FlowCondition) (ir.Type, error) {
	if len(cond) == 0 {
		return t, nil
	}
	if err := r.Values.Charge(len(cond)); err != nil {
		return ir.Type{}, err
	}
	// A successful assertion supplies a missing shape. Keep concrete
	// members and instantiated type arguments of a more precise value.
	if path == "" && (t.IsUnknown() || r.Library.IsDynamic(t)) {
		for _, p := range cond {
			if p.Kind == ir.Assertion && p.Positive && p.Target != nil {
				t = *p.Target
				t.Confidence = t.Confidence.Weaker(ir.Constrained)
				break
			}
		}
	}
	// Presence and value constrain different things. Exclusions on the
	// same value must be considered together, even across intervening tests.
	type key struct {
		member   string
		presence bool
	}
	groups := map[key][]ir.Predicate{}
	var order []key
	allowed := ir.AnyRuntimeKind
	for _, p := range cond {
		if p.Kind == ir.RuntimeCheck && p.Path == path {
			allowed &= p.Kinds
			continue
		}
		// A direct match also establishes the runtime category, even
		// when the original type is an open primitive or unknown.
		matched := p.Kind == ir.LiteralMatch && p.Positive
		if matched && p.Member == "" && p.Path == path {
			if err := r.Values.Charge(len(p.Values)); err != nil {
				return ir.Type{}, err
			}
			var kinds ir.RuntimeKinds
			for value := range p.Values {
				kinds |= (Projection{}).runtimeKinds(ir.Type{Intrinsic: ir.IntrinsicType(value.Kind)})
			}
			allowed &= kinds
		}
		// A successful chain cannot have short-circuited on an ancestor.
		// A comparison that still accepts undefined gives no such proof.
		defined := p.Kind == ir.RuntimeCheck && p.Kinds&ir.MayBeUndefined == 0
		if (defined || matched) && (path == "" || p.Path == path || strings.HasPrefix(p.Path, path+".")) {
			allowed &= ir.MayBePresent
		}
		// A tag can select a union branch, but cannot further narrow
		// a single declaration or an element behind a container layer.
		if t.Compound == nil || len(t.Layers) != 0 || p.Path != path || p.Member == "" && p.Kind != ir.LiteralMatch {
			continue
		}
		k := key{p.Member, p.Kind == ir.PropertyPresence}
		if groups[k] == nil {
			order = append(order, k)
		}
		groups[k] = append(groups[k], p)
	}
	if allowed != ir.AnyRuntimeKind {
		projection := Projection{Library: r.Library, Charge: r.Values.Charge, Runtime: r.Runtime}
		next, err := projection.restrictRuntime(t, allowed)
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
		props, err := r.Properties(t)
		_, declared := props[member]
		return declared, err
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
		props, err := r.Properties(t)
		if err != nil || props == nil {
			return true, err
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
	// +spec=Compare the binding itself only for singleton alternatives.
	// Excluding one literal cannot eliminate an open primitive.
	// +link=component://docs/analysis.md#控制流与类型收窄
	var domain []ir.Literal
	var err error
	if first.Member == "" {
		domain, err = LiteralDomain(t, r.Values.Charge)
	} else {
		domain, err = r.Domain(t, first.Member)
	}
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

// +spec=A computed tag can exclude a variant only when both inputs
// are closed literal domains. Resolving arbitrary member expressions
// here could depend on the very receiver being narrowed.
// +link=component://docs/languages.md#联合类型的条件收窄
func (p Projection) TagDomain(t ir.Type) ([]ir.Literal, error) {
	op := t.Expression
	if op == nil || op.Operator != ir.ConditionalType || !op.Distributive ||
		op.CheckedParameter.Valid() || op.WhenTrue == ir.OperandBranch || op.WhenFalse == ir.OperandBranch {
		return LiteralDomain(t, p.Charge)
	}
	args := make([]ir.Type, 2)
	for slot := range args {
		arg, err := p.Argument(t, slot)
		if err != nil {
			return nil, err
		}
		if domain, err := LiteralDomain(arg, p.Charge); err != nil || len(domain) == 0 {
			return nil, err
		}
		args[slot] = arg
	}
	// Use the checked operands directly. Do not re-read the application
	// or apply its substitutions a second time.
	t.TypeReference = ir.TypeReference{Operands: args}
	t.Bindings = nil
	eval := Evaluation{Projection: p}
	result, err := eval.Resolve(t)
	if err != nil {
		return nil, err
	}
	return LiteralDomain(result, p.Charge)
}
