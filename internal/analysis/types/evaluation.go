package types

import "github.com/compforge/codegraph/internal/ir"

// Evaluation shares the active projection's dependency reader and budget.
// Member and signature lookup need the declaring module's indexes.
type Evaluation struct {
	Projection
	Apparent  func(ir.Type) (ir.Type, error)
	Member    func(ir.Type, string) (ir.Type, error)
	Signature func(ir.Type, ir.TypeOperator) (ir.Type, error)
	active    map[evaluationKey]bool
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

	operand, err := e.Argument(t, 0)
	if err != nil || !operand.Known() {
		return ir.Type{}, err
	}
	base, err := e.Resolve(operand)
	if err != nil || !base.Known() {
		return ir.Type{}, err
	}
	if t.Expression.Operator != ir.NonNullableType && (base.Parameter.Owner.Path != "" || base.Compound != nil) {
		base, err = e.Apparent(base)
		if err != nil || !base.Known() {
			return ir.Type{}, err
		}
	}
	result, err := e.apply(*t.Expression, base)
	if err != nil || !result.Known() {
		return ir.Type{}, err
	}
	result, err = e.Resolve(result)
	if err != nil || !result.Known() {
		return ir.Type{}, err
	}
	return Wrap(result, ir.ValueExpr{Layers: t.Layers, MemberRules: t.MemberRules}, t.Confidence.Weaker(base.Confidence).Weaker(ir.Constrained)), nil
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
	if parts == nil {
		return t, nil
	}
	return Wrap(Compose(t.Compound.Kind, parts), ir.ValueExpr{Layers: t.Layers, MemberRules: t.MemberRules}, t.Confidence), nil
}

func (e *Evaluation) apply(op ir.TypeExpression, t ir.Type) (ir.Type, error) {
	switch op.Operator {
	case ir.MemberType:
		return e.Member(t, op.Member)
	case ir.PositionType:
		return e.Index(t, op.Index)
	case ir.NumericIndexType:
		if len(t.Layers) == 0 && t.Intrinsic == ir.Tuple {
			return e.Element(t)
		}
		return e.Key(t, ir.Number)
	case ir.StringIndexType:
		return e.Key(t, ir.String)
	case ir.ParameterTypes, ir.ReturnType:
		if len(t.Layers) != 0 || len(t.Filters) != 0 {
			return ir.Type{}, nil
		}
		return e.Signature(t, op.Operator)
	case ir.AwaitedType:
		return Awaited(t, e.Charge)
	case ir.NonNullableType:
		// Nullish alternatives have already been excluded from member evidence.
		return t, nil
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
	return Wrap(Join(parts), ir.ValueExpr{MemberRules: t.MemberRules}, t.Confidence), nil
}
