package module

import (
	"slices"

	"github.com/compforge/codegraph/internal/analysis/inference"
	"github.com/compforge/codegraph/internal/ir"
)

// Only a parameter bound by this signature can be inferred at its call.
// Resolve aliases in their declaration environment and cut recursive paths
// at a repeated application, without discarding independent arguments.
// +link=component://docs/analysis.md#泛型实参推导
func (v *valueResolver) collectInferenceConstraints(sig *ir.Signature, owner ir.SourceLocation) error {
	active := map[ir.SourceLocation]bool{}
	var path []ir.TypeProjection
	var callback, fromResult bool
	var constraints map[int][]ir.InferenceConstraint
	operandType := func(f ir.Facts, expr ir.ValueExpr, frames ir.TypeMapper) (ir.Type, error) {
		part, err := v.declared(f, expr, nil)
		if err != nil {
			return ir.Type{}, err
		}
		return v.instantiate(part, frames, nil)
	}
	var visit func(int, ir.Type) error
	visit = func(index int, t ir.Type) error {
		if len(t.Filters) != 0 {
			return nil
		}
		if t.Parameter.Owner == owner {
			if err := v.graph.Values.Charge(1 + len(path)); err != nil {
				return err
			}
			if constraints == nil {
				constraints = map[int][]ir.InferenceConstraint{}
			}
			slot := t.Parameter.Slot
			constraints[slot] = append(constraints[slot], ir.InferenceConstraint{Argument: index, CallbackResult: callback, Path: slices.Clone(path), Layers: t.Layers})
			return nil
		}
		if site := t.Structural; site.Path != "" {
			f := v.files[site.Path]
			at := ir.SourceLocation{Path: site.Path, Span: site.Span}
			if active[at] {
				return nil
			}
			active[at] = true
			defer delete(active, at)
			if result, ok := f.Values.Results[site.Span]; ok && fromResult {
				project := func(expr ir.ValueExpr, op ir.TypeOperator, slot int) error {
					if err := v.graph.Values.Charge(1); err != nil {
						return err
					}
					part, err := operandType(f, expr, t.Bindings)
					if err != nil {
						return err
					}
					path = append(path, ir.TypeProjection{Layers: t.Layers, Signature: op, Slot: slot})
					err = visit(index, part)
					path = path[:len(path)-1]
					return err
				}
				for slot, param := range f.Values.TypeArguments[site.Span] {
					if err := project(param, ir.ParameterTypes, slot); err != nil {
						return err
					}
				}
				return project(result, ir.ReturnType, 0)
			}
			if result, ok := f.Values.Results[site.Span]; ok && !callback && len(path) == 0 && len(t.Layers) == 0 {
				operand, err := operandType(f, result, t.Bindings)
				if err != nil {
					return err
				}
				callback = true
				err = visit(index, operand)
				callback = false
				return err
			}
			indexes := f.Values.Indexes[site.Span]
			if len(indexes) != 1 || len(indexes[0].Names) != 0 {
				return nil
			}
			sig := indexes[0]
			operand, err := v.readType(sig.Value, nil)
			if err != nil {
				return err
			}
			operand, err = v.instantiate(operand, t.Bindings, nil)
			if err != nil {
				return err
			}
			path = append(path, ir.TypeProjection{Layers: t.Layers, Index: true, Key: sig.Key})
			err = visit(index, operand)
			path = path[:len(path)-1]
			return err
		}
		at := t.Application
		if at.Path == "" || (!t.Symbol.Anchor.IsDeclaration() && t.Intrinsic == "") || active[at] {
			return nil
		}
		active[at] = true
		defer delete(active, at)
		f := v.files[at.Path]
		args := f.Values.TypeArguments[at.Span]
		if err := v.graph.Values.Charge(len(args)); err != nil {
			return err
		}
		for slot, expr := range args {
			if expr.Op != ir.NamedType && expr.Op != ir.IntrinsicValue && expr.Op != ir.ObjectType {
				continue
			}
			if err := v.ctx.Err(); err != nil {
				return err
			}
			operand, err := operandType(f, expr, t.Bindings)
			if err != nil {
				return err
			}
			path = append(path, ir.TypeProjection{Layers: t.Layers, Symbol: t.Symbol, Intrinsic: t.Intrinsic, Slot: slot})
			if err := visit(index, operand); err != nil {
				return err
			}
			path = path[:len(path)-1]
		}
		return nil
	}
	for index, param := range sig.Parameters {
		if err := visit(index, param); err != nil {
			return err
		}
	}
	sig.InferenceConstraints = constraints
	constraints = nil
	fromResult = true
	if err := visit(0, sig.Result()); err != nil {
		return err
	}
	sig.ResultConstraints = constraints
	return nil
}

// +spec=Written type arguments take precedence even when unsupported.
// Both inferred and explicit operands use the same per-application slot.
// +link=component://docs/analysis.md#泛型实参推导
func (v *valueResolver) typeArgument(site ir.ExpressionKey, read inference.ReadType, member inference.ReadMember) (ir.TypeSet, error) {
	f := v.files[site.Path]
	if f.Values == nil || site.Slot < 0 {
		return nil, nil
	}
	var t ir.Type
	var err error
	if args, written := f.Values.TypeArguments[site.Span]; written {
		if site.Slot >= len(args) {
			return nil, nil
		}
		arg := args[site.Slot]
		if arg.Op == ir.AliasValue {
			t, err = v.readType(ir.ExpressionKey{Path: f.Path, Span: arg.Input}, read)
		} else {
			t, err = v.declared(f, arg, read)
		}
	} else if call := f.Values.Values[site.Span]; call.Op == ir.CallResult || call.Op == ir.MethodResult {
		operands := f.Values.Arguments[site.Span]
		callee, receiver, resolveErr := v.callSignature(f, call, read, member)
		if resolveErr != nil {
			return nil, resolveErr
		}
		ref := commonSignature(callee)
		signature := v.graph.Signatures[ref]
		// Choose by the declared source, never by which worklist fact arrives first.
		if model, ok := v.libraryMethod(receiver, call.Name); ok {
			t, err = libraryCall(f, receiver, call, model).InferArgument(v.projection(read), site.Slot)
		} else if constraints := signature.InferenceConstraints[site.Slot]; len(constraints) > 0 {
			t, err = v.projection(read).InferArgument(site.Path, operands, constraints)
		} else if f.Values.Contexts[site.Span].Kind != 0 {
			constraints := signature.ResultConstraints[site.Slot]
			if result := signature.Result(); result.Expression != nil && result.Expression.Operator == ir.MemberType {
				constraints, err = v.indexedResultConstraints(ref, site.Slot, result, read)
				if err != nil {
					return nil, err
				}
			}
			if len(constraints) > 0 {
				t, err = v.projection(read).InferResult(ir.ExpectedTypeKey(site.Path, site.Span), constraints)
				t.Confidence = t.Confidence.Weaker(callee.Confidence)
			}
		}
	}
	if err != nil || !t.Known() {
		return nil, err
	}
	return ir.TypeSet{t}, nil
}

// A result such as Job<T>["run"] can reference a signature in a later
// document. Resolve it with symbolic T before applying this call's arguments.
// +link=component://docs/analysis.md#上下文类型
func (v *valueResolver) indexedResultConstraints(ref ir.Ref, slot int, result ir.Type, read inference.ReadType) ([]ir.InferenceConstraint, error) {
	pattern, err := v.evaluate(result, read)
	if err != nil || !ref.IsDeclaration() || !pattern.Symbol.Anchor.IsDeclaration() {
		return nil, err
	}
	owner := ir.SourceLocation{Path: ref.Path, Span: v.files[ref.Path].Declarations[ref.Declaration].NameSpan}
	params := v.graph.Signatures[pattern.Symbol.Anchor].Parameters
	if err := v.graph.Values.Charge(len(params)); err != nil {
		return nil, err
	}
	var constraints []ir.InferenceConstraint
	for i, param := range params {
		if !param.Parameter.Valid() {
			continue
		}
		t, err := v.instantiate(param, pattern.Bindings, read)
		if err != nil || !t.Known() {
			return nil, err
		}
		if t.Parameter.Owner == owner && t.Parameter.Slot == slot && len(t.Filters) == 0 {
			step := ir.TypeProjection{Signature: ir.ParameterTypes, Slot: i, Layers: pattern.Layers}
			constraints = append(constraints, ir.InferenceConstraint{Path: []ir.TypeProjection{step}, Layers: t.Layers})
		}
	}
	return constraints, nil
}

// The same method instantiated on different receivers still declares a
// single set of positional constraints for its own type parameters.
func commonSignature(t ir.Type) ir.Ref {
	if t.Compound == nil {
		return t.Symbol.Anchor
	}
	if t.Compound.Kind != ir.Union {
		return ir.Ref{}
	}
	var ref ir.Ref
	for i, part := range t.Compound.Parts {
		if i == 0 {
			ref = part.Symbol.Anchor
		}
		if part.Symbol.Anchor != ref {
			return ir.Ref{}
		}
	}
	return ref
}
