package types

import (
	"slices"

	"github.com/compforge/codegraph/internal/ir"
)

// LibraryCall pairs an immutable model with the evidence at one call.
// Arguments contains only the positional prefix before the first spread.
type LibraryCall struct {
	Method           ir.LibraryMethod
	Receiver         ir.Type
	Site             ir.SourceLocation
	Arguments        []ir.Span
	IntegerArguments map[ir.Span]int
	Spread           bool
	Explicit         bool
}

func LibraryBindings(receiver ir.Type) ir.TypeMapper {
	if element := ArrayElement(receiver); element.Known() {
		return modelArgument(element)
	}
	return append(ir.TypeMapper{{TypeReference: receiver.TypeReference}}, receiver.Bindings...)
}

func modelArgument(t ir.Type) ir.TypeMapper {
	return ir.TypeMapper{{TypeReference: ir.TypeReference{Operands: []ir.Type{t}}}}
}

// +spec=The callback context and result inference use the same argument
// position. A state parameter reads the result's call-local type argument
// lazily so a missing seed cannot block other parameters.
// +link=component://docs/analysis.md#库签名实例化
func (c LibraryCall) CallbackType(slot int) ir.Type {
	cb := c.Method.Callback
	if slot != cb.Argument || len(cb.Parameters) == 0 {
		return ir.Type{}
	}
	params := cb.Parameters
	frames := LibraryBindings(c.Receiver)
	if state := cb.State; state != nil {
		params = slices.Clone(params)
		params[state.Parameter] = ir.Type{Parameter: ir.TypeParameter{Owner: c.Site}, Confidence: ir.Constrained}
		frames = append(frames, ir.Substitution{Owner: c.Site, TypeReference: ir.TypeReference{Application: c.Site}})
	}
	return ir.Type{Intrinsic: ir.Callback, TypeReference: ir.TypeReference{Operands: params}, Bindings: frames, Confidence: c.Receiver.Confidence}
}

// A library transform binds one method type argument. Derive its source
// from the callback model so the adapter only declares each position once.
func (c LibraryCall) constraints(slot int) []ir.InferenceConstraint {
	cb := c.Method.Callback
	if slot == 0 {
		switch {
		case cb.State != nil:
			return []ir.InferenceConstraint{{Argument: cb.State.InitialArgument}}
		case cb.Transform == ir.MapElements:
			return []ir.InferenceConstraint{{Argument: cb.Argument, Path: []ir.TypeProjection{{Signature: ir.ReturnType}}}}
		}
	}
	return c.Method.InferenceConstraints[slot]
}

// InferArgument is called only for unwritten slots. An unknown operand
// and a spread hiding a position must never trigger an omission rule.
func (c LibraryCall) InferArgument(p Projection, slot int) (ir.Type, error) {
	state := c.Method.Callback.State
	if slot == 0 && state != nil && state.WhenOmitted != 0 && len(c.Arguments) == state.InitialArgument && !c.Spread {
		return p.Yield(c.Receiver, state.WhenOmitted)
	}
	return p.InferArgument(c.Site.Path, c.Arguments, c.constraints(slot))
}

// A written mapping result is already the output element. Only an
// inferred callback result needs one layer of flattening.
func (c LibraryCall) flattenDepth() (int, bool) {
	if c.Method.Callback.Transform == ir.MapElements {
		if c.Explicit {
			return 0, true
		}
		return 1, true
	}
	if c.Explicit || c.Spread || len(c.Arguments) > 1 {
		return 0, false
	}
	if len(c.Arguments) == 0 {
		return 1, true
	}
	depth, known := c.IntegerArguments[c.Arguments[0]]
	return depth, known
}

// +spec=Selection refines only the tested callback parameter. Mapping
// and reduction read the solved argument, respecting written types.
// +link=component://docs/analysis.md#库签名实例化
func (c LibraryCall) Result(e *Evaluation, predicate func(ir.SourceLocation, int) (ir.Type, error)) (ir.Type, error) {
	result := c.Method.Result()
	if !result.Known() {
		return ir.Type{}, nil
	}
	cb := c.Method.Callback
	if c.Method.Collect != 0 && (c.Explicit || c.Spread || len(c.Arguments) != 1) {
		return ir.Type{}, nil
	}
	frames := LibraryBindings(c.Receiver)
	switch {
	case cb.Transform == ir.RefineElement:
		if cb.Argument < len(c.Arguments) {
			target, err := predicate(ir.SourceLocation{Path: c.Site.Path, Span: c.Arguments[cb.Argument]}, cb.ElementParameter)
			if err != nil {
				return ir.Type{}, err
			}
			if target.Known() {
				frames = modelArgument(target)
			}
		}
	case len(c.constraints(0)) > 0:
		if len(c.Arguments) == 0 || len(cb.Parameters) > 0 && cb.Argument >= len(c.Arguments) {
			return ir.Type{}, nil
		}
		arg, err := e.Read(ir.ExpressionKey{Path: c.Site.Path, Span: c.Site.Span, Role: ir.TypeArgument})
		if err != nil || !arg.Known() {
			return ir.Type{}, err
		}
		if c.Explicit {
			arg, err = e.Resolve(arg)
			if err != nil || !arg.Known() {
				return ir.Type{}, err
			}
		} else if c.Method.Collect != 0 {
			source, err := e.Apparent(arg)
			if err != nil || !source.Known() {
				return ir.Type{}, err
			}
			arg, err = e.Collect(source, c.Method.Collect)
			if err != nil || !arg.Known() {
				return ir.Type{}, err
			}
		}
		frames = modelArgument(arg)
	}
	t, err := Substitute(result, frames, e.Read, e.Charge)
	if err == nil && c.Method.Flatten {
		depth, known := c.flattenDepth()
		if !known {
			return ir.Type{}, nil
		}
		t, err = e.Flatten(t, depth)
	}
	t.Confidence = t.Confidence.Weaker(c.Receiver.Confidence).Weaker(ir.Constrained)
	return t, err
}
