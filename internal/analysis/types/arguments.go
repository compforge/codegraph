package types

import (
	"slices"

	"github.com/compforge/codegraph/internal/ir"
)

// +spec=All participating arguments must agree before a slot can produce
// a proof. An incomplete solve must not publish a transient first match.
// +link=component://docs/analysis.md#泛型实参推导
func (p Projection) InferArgument(path string, args []ir.Span, constraints []ir.InferenceConstraint) (ir.Type, error) {
	m := argumentMatcher{Projection: p}
	return m.infer(constraints, func(c ir.InferenceConstraint) (ir.ExpressionKey, ir.Type, error) {
		if c.Argument < 0 || c.Argument >= len(args) {
			return ir.ExpressionKey{}, ir.Type{}, nil
		}
		site := ir.ExpressionKey{Path: path, Span: args[c.Argument]}
		read := p.Read
		// Only a direct callback argument has call-site bindings. After
		// a projection the signature comes from the selected value.
		if len(c.Path) != 0 && c.Path[0].Signature == ir.ReturnType && len(c.Path[0].Layers) == 0 {
			read = p.CallbackSignature
		}
		t, err := read(site)
		return site, t, err
	})
}

// InferResult matches the declared result pattern against its use site's
// expected type. The inferred value of the call cannot supply this evidence.
func (p Projection) InferResult(expected ir.ExpressionKey, constraints []ir.InferenceConstraint) (ir.Type, error) {
	if expected.Path == "" {
		return ir.Type{}, nil
	}
	// An expected result supplies no value whose fields we can inspect.
	p.PropertyConstraints = nil
	m := argumentMatcher{Projection: p}
	return m.infer(constraints, func(ir.InferenceConstraint) (ir.ExpressionKey, ir.Type, error) {
		t, err := p.Read(expected)
		return expected, t, err
	})
}

type argumentMatcher struct {
	Projection
	active map[ir.SymbolID]bool
}

func (p *argumentMatcher) infer(constraints []ir.InferenceConstraint, source func(ir.InferenceConstraint) (ir.ExpressionKey, ir.Type, error)) (ir.Type, error) {
	// Choose the evidence set before reading any facts. A callback
	// that takes T can depend on the very T its result would infer.
	independent := false
	for _, c := range constraints {
		if !c.Contextual {
			independent = true
			break
		}
		if err := p.Charge(1); err != nil {
			return ir.Type{}, err
		}
	}
	var result ir.Type
	for _, c := range constraints {
		if independent && c.Contextual {
			continue
		}
		if err := p.Charge(1 + len(c.Path)); err != nil {
			return ir.Type{}, err
		}
		site, t, err := source(c)
		if err != nil || !t.Known() {
			return ir.Type{}, err
		}
		// +spec=Only a literal supplied directly at this site can prove
		// omission. Unknown values and aliases still require a projection.
		// +link=component://docs/analysis.md#泛型实参推导
		if len(c.Path) > 0 && c.Path[0].Optional && site.Path != "" && site == t.Structural && p.OmittedProperty(site, c.Path[0].Property) {
			continue
		}
		for _, step := range c.Path {
			t, err = p.projectType(site, t, step)
			if err != nil || !t.Known() {
				return ir.Type{}, err
			}
			// Only the outer object is read at the argument site.
			site = ir.ExpressionKey{}
		}
		if len(t.Layers) < len(c.Layers) || !slices.Equal(t.Layers[:len(c.Layers)], c.Layers) {
			return ir.Type{}, nil
		}
		t.Layers = t.Layers[len(c.Layers):]
		if result.Known() {
			if !result.SameType(t) {
				return ir.Type{}, nil
			}
			t.Confidence = t.Confidence.Weaker(result.Confidence)
		}
		result = t
		result.Confidence = result.Confidence.Weaker(ir.Constrained)
	}
	return result, nil
}

func (p *argumentMatcher) projectType(site ir.ExpressionKey, t ir.Type, step ir.TypeProjection) (ir.Type, error) {
	if len(t.Layers) < len(step.Layers) || !slices.Equal(t.Layers[:len(step.Layers)], step.Layers) {
		return ir.Type{}, nil
	}
	t.Layers = t.Layers[len(step.Layers):]
	if step.Await != "" {
		return p.Await(t, step.Await)
	}
	if step.Iteration != 0 {
		return p.Yield(t, step.Iteration)
	}
	if step.Index {
		// +spec=Enumeration joins values, so a fresh empty alternative
		// contributes no elements. Every other branch must supply a type.
		// +link=component://docs/analysis.md#索引签名
		if step.Key == "" && isUnion(t) {
			return p.Distribute(t, func(part ir.Type) (ir.Type, error) {
				if part.Fresh && p.EmptyAlternative != nil && p.EmptyAlternative(site, part.Structural) {
					return ir.Type{Intrinsic: ir.Never, Confidence: part.Confidence}, nil
				}
				return p.Key(part, "")
			})
		}
		return p.Key(t, step.Key)
	}
	if len(t.Layers) != 0 {
		return ir.Type{}, nil
	}
	if len(step.Layers) != 0 {
		site = ir.ExpressionKey{}
	}
	if (step.Signature == ir.ReturnType || step.Width > 0) && isUnion(t) {
		step.Layers = nil
		return p.projectUnion(t, func(part ir.Type) (ir.Type, error) {
			return p.projectType(site, part, step)
		})
	}
	if step.Property != "" {
		return p.Property(site, t, step.Property)
	}
	if len(t.Filters) != 0 {
		return ir.Type{}, nil
	}
	switch step.Signature {
	case ir.ParameterTypes:
		return p.Parameter(t, step.Slot)
	case ir.ReturnType:
		result, err := p.Result(t)
		result.Confidence = result.Confidence.Weaker(t.Confidence)
		return result, err
	}
	if step.Width > 0 && (t.Intrinsic != ir.Tuple || p.tupleWidth(t, 0) != step.Width) {
		return ir.Type{}, nil
	}
	if t.Symbol == step.Symbol && t.Intrinsic == step.Intrinsic {
		return projectOperand(t, step.Slot, p.Read, p.Charge)
	}
	return p.inferFromProperties(site, t, step)
}

// +spec=Only a different constructor may supply structural evidence. A
// pending operand of the same constructor must retain its solver dependency.
// +link=component://docs/analysis.md#泛型实参推导
func (p *argumentMatcher) inferFromProperties(site ir.ExpressionKey, t ir.Type, step ir.TypeProjection) (ir.Type, error) {
	if p.PropertyConstraints == nil || p.active[step.Symbol] {
		return ir.Type{}, nil
	}
	paths, err := p.PropertyConstraints(step.Symbol)
	if err != nil || len(paths[step.Slot]) == 0 {
		return ir.Type{}, err
	}
	fields := paths[step.Slot]
	if p.active == nil {
		p.active = map[ir.SymbolID]bool{}
	}
	p.active[step.Symbol] = true
	defer delete(p.active, step.Symbol)
	return p.infer(fields, func(ir.InferenceConstraint) (ir.ExpressionKey, ir.Type, error) {
		return site, t, nil
	})
}
