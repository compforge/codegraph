package types

import "github.com/compforge/codegraph/internal/ir"

// ParameterList keeps the fixed tuple lazy. The optional rest type uses
// the same declaration environment, even for a forwarded method signature.
type ParameterList struct {
	Fixed ir.Type
	Rest  *ir.Type
}

// +spec=A rest parameter supplies a sequence, not one additional slot.
// Resolve it only when a requested position crosses the fixed prefix.
// +link=component://docs/analysis.md#形参位置与剩余参数
func (e *Evaluation) ParameterAt(params ParameterList, slot int) (ir.Type, error) {
	if slot < 0 || !params.Fixed.Known() {
		return ir.Type{}, nil
	}
	n := e.tupleWidth(params.Fixed, 0)
	if slot < n {
		return e.Argument(params.Fixed, slot)
	}
	rest, err := e.restType(params)
	if err != nil || !rest.Known() {
		return ir.Type{}, err
	}
	return e.Index(rest, slot-n)
}

func (e *Evaluation) restType(params ParameterList) (ir.Type, error) {
	if params.Rest == nil {
		return ir.Type{}, nil
	}
	if err := e.Charge(1); err != nil {
		return ir.Type{}, err
	}
	t, err := Substitute(*params.Rest, params.Fixed.Bindings, e.Read, e.Charge)
	if err != nil {
		return ir.Type{}, err
	}
	// Reuse the active evaluation so Parameters<Self> cannot prove itself.
	t, err = e.Resolve(t)
	tuple := t.Intrinsic == ir.Tuple && len(t.Layers) == 0
	if err != nil || len(t.Filters) != 0 || !(tuple || ArrayElement(t).Known()) {
		return ir.Type{}, err
	}
	t.Confidence = t.Confidence.Weaker(params.Fixed.Confidence)
	return t, nil
}

// BindingSuffix preserves tuple positions, while a uniform iterable
// supplies the element type of the new array.
// +link=component://docs/analysis.md#解构与剩余绑定
func (e *Evaluation) BindingSuffix(t ir.Type, start int) (ir.Type, error) {
	if isUnion(t) {
		return e.projectUnion(t, func(part ir.Type) (ir.Type, error) { return e.BindingSuffix(part, start) })
	}
	if len(t.Layers) == 0 && t.Intrinsic == ir.Tuple {
		if len(t.Filters) != 0 {
			return ir.Type{}, nil
		}
		if err := e.Charge(1); err != nil {
			return ir.Type{}, err
		}
		t.Confidence = t.Confidence.Weaker(ir.Constrained)
		if t.TupleView != nil {
			// Keep an open array tail open. Its representative width for
			// iteration is not an upper bound on the number of positions.
			view := *t.TupleView
			view.Start += start
			t.TupleView = &view
			return t, nil
		}
		return e.ParameterSuffix(ParameterList{Fixed: t}, start)
	}
	item, err := e.Yield(t, ir.SyncIteration)
	if err != nil || !item.Known() {
		return ir.Type{}, err
	}
	return ArrayOf(item), nil
}

// ParameterSuffix serves both Parameters<F> (start zero) and a callback's
// rest binding. Preserve the source slots instead of publishing a tuple of
// tentative values while the solver is still discovering their types.
func (e *Evaluation) ParameterSuffix(params ParameterList, start int) (ir.Type, error) {
	if start < 0 || !params.Fixed.Known() {
		return ir.Type{}, nil
	}
	if start == 0 && params.Rest == nil {
		return params.Fixed, nil
	}
	n := e.tupleWidth(params.Fixed, 0)
	rest, err := e.restType(params)
	if err != nil || params.Rest != nil && !rest.Known() {
		return ir.Type{}, err
	}
	if start >= n {
		if !rest.Known() {
			return TupleOf(), nil
		}
		if start == n || len(rest.Layers) != 0 {
			return rest, nil
		}
	}
	return ir.Type{
		Intrinsic: ir.Tuple, Confidence: params.Fixed.Confidence.Weaker(ir.Constrained),
		TupleView: &ir.TupleView{Prefix: params.Fixed, Tail: rest, Start: start, Split: n},
	}, nil
}
