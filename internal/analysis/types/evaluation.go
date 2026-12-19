package types

import "github.com/compforge/codegraph/internal/ir"

// Evaluation shares the active projection's dependency reader and budget.
// Member and signature lookup need the declaring module's indexes.
type Evaluation struct {
	Projection
	Parameters       func(ir.Type) (ParameterList, error)
	Apparent         func(ir.Type) (ir.Type, error)
	Properties       func(ir.Type) (map[string]bool, error)
	DirectProperties func(ir.Type) map[string]bool
	DeclaredLayers   func(ir.Type, string) ([]ir.TypeLayer, error)
	Domain           func(ir.Type, string) ([]ir.Literal, error)
	Member           func(ir.Type, string) (ir.Type, error)
	active           map[evaluationKey]bool
}

type evaluationKey struct {
	expression, application ir.SourceLocation
}

// +spec=Evaluate a type at its use, after substitution. A missing operand
// suspends the entire projection. Repeated applications on the active path
// cannot supply their own proof.
// +link=component://docs/analysis.md#类型求值
func (e *Evaluation) Resolve(t ir.Type) (ir.Type, error) {
	if t.Expression == nil {
		if t.Compound == nil {
			return t, nil
		}
		return e.resolveParts(t)
	}
	key := evaluationKey{expression: t.Application}
	if len(t.Bindings) > 0 {
		key.application = t.Bindings[0].Application
	}
	if e.active[key] {
		return ir.Type{}, nil
	}
	if e.active == nil {
		e.active = make(map[evaluationKey]bool)
	}
	e.active[key] = true
	defer delete(e.active, key)

	base, err := e.resolvedArgument(t, 0)
	if err != nil || !base.Known() {
		return ir.Type{}, err
	}
	// A bound supplies a member scope but cannot replace an uninstantiated
	// operand when deciding which alternatives belong to the result.
	op := t.Expression.Operator
	if op == ir.ConditionalType {
		result, err := e.conditional(t, base)
		if err != nil || !result.Known() {
			return ir.Type{}, err
		}
		return Wrap(result, modifiers(t), t.Confidence.Weaker(base.Confidence).Weaker(ir.Constrained)), nil
	}
	if op != ir.NonNullableType && (base.Parameter.Owner.Path != "" || base.Compound != nil) {
		base, err = e.Apparent(base)
		if err != nil || !base.Known() {
			return ir.Type{}, err
		}
	}
	result, err := e.apply(t, base)
	if err != nil || !result.Known() {
		return ir.Type{}, err
	}
	result, err = e.Resolve(result)
	if err != nil || !result.Known() {
		return ir.Type{}, err
	}
	return Wrap(result, modifiers(t), t.Confidence.Weaker(base.Confidence).Weaker(ir.Constrained)), nil
}

func (e *Evaluation) resolvedArgument(app ir.Type, slot int) (ir.Type, error) {
	operand, err := e.Argument(app, slot)
	if err != nil || !operand.Known() {
		return ir.Type{}, err
	}
	return e.Resolve(operand)
}

// +spec=Resolve the entire key domain under the same substitutions as the
// object. An unknown key can change both inclusion and exclusion.
// +link=component://docs/analysis.md#类型求值
func (e *Evaluation) MemberFilter(application ir.Type) (ir.MemberFilter, ir.Confidence, error) {
	keys, err := e.resolvedArgument(application, 1)
	if err != nil || !keys.Known() {
		return ir.MemberFilter{}, "", err
	}
	names, err := stringDomain(keys, e.Charge)
	if err != nil || len(names) == 0 {
		return ir.MemberFilter{}, "", err
	}
	filter := ir.MemberFilter{Include: application.Expression.Operator == ir.PickType, Names: names}
	return filter, keys.Confidence, nil
}

func (e *Evaluation) resolveParts(t ir.Type) (ir.Type, error) {
	var parts []ir.Type
	for i, part := range t.Compound.Parts {
		if part.Expression == nil && part.Compound == nil {
			continue
		}
		resolved, err := e.Resolve(part)
		if err != nil || !resolved.Known() {
			return ir.Type{}, err
		}
		if part.Compound != nil && resolved.Compound == part.Compound {
			continue
		}
		if parts == nil {
			if err := e.Charge(len(t.Compound.Parts)); err != nil {
				return ir.Type{}, err
			}
			parts = append([]ir.Type(nil), t.Compound.Parts...)
		}
		parts[i] = resolved
	}
	if parts != nil {
		t = Wrap(Compose(t.Compound.Kind, parts), modifiers(t), t.Confidence)
	}
	return e.reduceIntersection(t)
}

func (e *Evaluation) apply(application, t ir.Type) (ir.Type, error) {
	op := application.Expression
	switch op.Operator {
	case ir.PickType, ir.OmitType:
		filter, confidence, err := e.MemberFilter(application)
		if err != nil || len(filter.Names) == 0 {
			return ir.Type{}, err
		}
		rules := ir.MemberRules{Filters: []ir.MemberFilter{filter}}
		return Wrap(t, ir.ValueExpr{MemberRules: rules}, confidence), nil
	case ir.MemberType:
		return e.Member(t, op.Member)
	case ir.PositionType:
		return e.Index(t, op.Index)
	case ir.NumericIndexType:
		if len(t.Layers) == 0 && t.Intrinsic == ir.Tuple {
			return e.Yield(t, ir.SyncIteration)
		}
		return e.Key(t, ir.Number)
	case ir.StringIndexType:
		return e.Key(t, ir.String)
	case ir.ParameterTypes, ir.ReturnType:
		if len(t.Layers) != 0 || len(t.Filters) != 0 {
			return ir.Type{}, nil
		}
		if op.Operator == ir.ReturnType {
			return e.Result(t)
		}
		params, err := e.Parameters(t)
		if err != nil {
			return ir.Type{}, err
		}
		return e.ParameterSuffix(params, 0)
	case ir.AwaitedType:
		return Awaited(t, e.Charge)
	case ir.NonNullableType:
		return e.NonNullable(t)
	}
	return ir.Type{}, nil
}

// Awaited unwraps consecutive promise layers and distributes over unions.
// A promise inside an array stays inside that array.
func Awaited(t ir.Type, charge func(int) error) (ir.Type, error) {
	for len(t.Layers) > 0 && t.Layers[0] == ir.PromiseLayer {
		t.Layers = t.Layers[1:]
	}
	if len(t.Layers) > 0 || t.Compound == nil || t.Compound.Kind != ir.Union {
		return t, nil
	}
	if err := charge(len(t.Compound.Parts)); err != nil {
		return ir.Type{}, err
	}
	parts := make([]ir.Type, len(t.Compound.Parts))
	for i, part := range t.Compound.Parts {
		next, err := Awaited(part, charge)
		if err != nil {
			return ir.Type{}, err
		}
		parts[i] = next
	}
	return Wrap(Join(parts), modifiers(t), t.Confidence), nil
}
