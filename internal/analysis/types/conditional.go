package types

import (
	"slices"

	"github.com/compforge/codegraph/internal/ir"
)

// +spec=Distribute only after substitution. A parameter-dependent test
// stays symbolic. A missing solver fact suspends the entire result.
// +link=component://docs/analysis.md#条件类型求值
func (e *Evaluation) conditional(app, source ir.Type) (ir.Type, error) {
	if app.Expression.Distributive && source.IsNever() {
		return source, nil
	}
	var err error
	parts := []ir.Type{source}
	if app.Expression.Distributive {
		parts, err = e.alternatives(source)
		if err != nil || len(parts) == 0 {
			return ir.Type{}, err
		}
	}
	var target ir.Type
	confidence := app.Confidence
	for i, part := range parts {
		if part.IsNever() && app.Expression.Distributive {
			continue
		}
		// Both the target and the selected branch see this alternative.
		// Other parameters of the same declaration retain their bindings.
		instance := app
		if p := app.Expression.CheckedParameter; p.Valid() {
			instance.Bindings = slices.Concat(ir.TypeMapper{{
				Owner: p.Owner, Single: true, Slot: p.Slot,
				TypeReference: ir.TypeReference{Operands: []ir.Type{part}},
			}}, app.Bindings)
			target = ir.Type{}
		}
		if !target.Known() {
			target, err = e.resolvedArgument(instance, 1)
			if err != nil || !target.Known() {
				return ir.Type{}, err
			}
			confidence = confidence.Weaker(target.Confidence)
		}
		match, err := e.assignableTo(part, target)
		if err != nil || match == undetermined {
			return ir.Type{}, err
		}
		if match == dependent {
			// Keep the target and both unselected branches in their original
			// environment. Only a distributed input needs a partial replacement.
			ref := app.TypeReference
			if len(parts) > 1 {
				ref.Operands = []ir.Type{part}
				if len(app.Operands) > 1 {
					ref.Operands = slices.Concat(ref.Operands, app.Operands[1:])
				}
			}
			parts[i] = ir.Type{
				Expression: app.Expression, Bindings: app.Bindings, Confidence: app.Confidence,
				TypeReference: ref,
			}
			continue
		}
		selected, err := e.branch(instance, part, match)
		if err != nil || !selected.Known() {
			return ir.Type{}, err
		}
		parts[i] = selected
	}
	result := Join(parts)
	result.Confidence = result.Confidence.Weaker(confidence)
	return result, nil
}

// Only the selected branch is read. For T extends U ? Box<T> : ...,
// Box sees this alternative of T while sibling parameters keep their bindings.
func (e *Evaluation) branch(app, part ir.Type, match assignability) (ir.Type, error) {
	op := app.Expression
	branch, slot := op.WhenTrue, 2
	if match == incompatible {
		branch, slot = op.WhenFalse, 3
	}
	switch branch {
	case ir.InputBranch:
		return part, nil
	case ir.NeverBranch:
		return ir.Type{Intrinsic: ir.Never, Confidence: ir.Constrained}, nil
	case ir.OperandBranch:
		return e.resolvedArgument(app, slot)
	}
	return ir.Type{}, nil
}
