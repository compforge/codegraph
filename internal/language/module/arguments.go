package module

import (
	"maps"
	"slices"

	"github.com/compforge/codegraph/internal/analysis/inference"
	"github.com/compforge/codegraph/internal/analysis/types"
	"github.com/compforge/codegraph/internal/ir"
)

// Only collect paths to parameters bound by this declaration. Interface
// fields and function parameters can refer to independently bound slots.
// Resolve aliases in their declaration environment and cut recursive paths
// at a repeated application, without discarding independent arguments.
// +link=component://docs/analysis.md#泛型实参推导
func (v *valueResolver) collectInferenceConstraints(owner ir.SourceLocation, patterns []ir.Type, fromResult bool, read func(ir.ExpressionKey) (ir.Type, error)) (ir.SlotConstraints, error) {
	active := map[ir.SourceLocation]bool{}
	var path []ir.TypeProjection
	var contextSlots []int
	constraints := make(ir.SlotConstraints)
	operandType := func(f ir.Facts, expr ir.ValueExpr, frames ir.TypeMapper) (ir.Type, error) {
		part, err := v.annotation(f, expr, read)
		if err != nil {
			return ir.Type{}, err
		}
		return types.Substitute(part, frames, read, v.graph.Values.Charge)
	}
	var visit func(int, ir.Type) error
	visit = func(index int, t ir.Type) error {
		if len(t.Filters) != 0 {
			return nil
		}
		// +spec=An input must satisfy every intersection constituent.
		// Combine the paths before solving so conflicts block the slot.
		// +link=component://docs/analysis.md#泛型实参推导
		if !fromResult && t.Compound != nil && t.Compound.Kind == ir.Intersection {
			if err := v.graph.Values.Charge(len(t.Compound.Parts)); err != nil {
				return err
			}
			for _, part := range t.Compound.Parts {
				if len(t.Layers) != 0 {
					part.Layers = slices.Concat(t.Layers, part.Layers)
				}
				if err := visit(index, part); err != nil {
					return err
				}
			}
			return nil
		}
		if t.Parameter.Owner == owner {
			if err := v.graph.Values.Charge(1 + len(path)); err != nil {
				return err
			}
			slot := t.Parameter.Slot
			constraints[slot] = append(constraints[slot], ir.InferenceConstraint{
				Argument: index, Path: slices.Clone(path), Layers: t.Layers,
				Contextual: slices.Contains(contextSlots, slot),
			})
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
			project := func(expr ir.ValueExpr, step ir.TypeProjection) error {
				part, err := operandType(f, expr, t.Bindings)
				if err != nil {
					return err
				}
				step.Layers = t.Layers
				path = append(path, step)
				err = visit(index, part)
				path = path[:len(path)-1]
				return err
			}
			if result, ok := f.Values.Results[site.Span]; ok {
				// A callback contributes its output at any depth. Its own
				// inputs receive context, unless matching an expected result.
				if !fromResult && result.Op == 0 {
					return nil
				}
				params := f.Values.Parameters[site.Span]
				if len(params) == 0 {
					params = f.Values.TypeArguments[site.Span]
				}
				if err := v.graph.Values.Charge(1 + len(params)); err != nil {
					return err
				}
				start := len(contextSlots)
				for slot, param := range params {
					if fromResult {
						if err := project(param, ir.TypeProjection{Signature: ir.ParameterTypes, Slot: slot}); err != nil {
							return err
						}
						continue
					}
					input, err := operandType(f, param, t.Bindings)
					if err != nil {
						return err
					}
					if input.Parameter.Owner == owner {
						contextSlots = append(contextSlots, input.Parameter.Slot)
					}
				}
				err := project(result, ir.TypeProjection{Signature: ir.ReturnType})
				contextSlots = contextSlots[:start]
				return err
			}
			if !fromResult {
				fields := f.Values.Objects[site.Span]
				if err := v.graph.Values.Charge(len(fields)); err != nil {
					return err
				}
				for _, name := range slices.Sorted(maps.Keys(fields)) {
					indices := fields[name]
					if len(indices) != 1 || name == "" {
						continue
					}
					d := f.Declarations[indices[0]]
					field := f.Values.Values[d.NameSpan]
					if d.Kind == "method" {
						if accessor(d) != "" || f.Lexical.Generic(d.NameSpan) {
							continue
						}
						field = ir.ValueExpr{Op: ir.FunctionType, Input: d.NameSpan}
					}
					if err := project(field, ir.TypeProjection{Property: name, Optional: !t.Presence.Required(!field.Optional)}); err != nil {
						return err
					}
				}
			}
			indexes := f.Values.Indexes[site.Span]
			if len(indexes) != 1 || indexes[0].Key == "" || len(indexes[0].Names) != 0 {
				return nil
			}
			sig := indexes[0]
			operand, err := read(sig.Value)
			if err != nil {
				return err
			}
			operand, err = types.Substitute(operand, t.Bindings, read, v.graph.Values.Charge)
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
			if expr.Op != ir.NamedType && expr.Op != ir.IntrinsicValue && expr.Op != ir.ObjectType && expr.Op != ir.FunctionType {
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
	for index, pattern := range patterns {
		if err := visit(index, pattern); err != nil {
			return nil, err
		}
	}
	return constraints, nil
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
	} else if call := f.Values.Values[site.Span]; call.Op == ir.IntrinsicValue && call.Application == site.Span {
		inputs := v.library.Types[call.Intrinsic].Constructor[site.Slot]
		t, err = v.projection(read).InferArgument(site.Path, f.Values.Arguments[site.Span], inputs)
	} else if call.Op == ir.CallResult && site.Slot == 0 && externalDeclaration(f, call.Name, "", call.Input, valueDeclarations).IndexedResult {
		t, err = v.indexedResultArgument(f, call, read)
	} else if call.Op == ir.CallResult || call.Op == ir.MethodResult || call.Op == ir.ConstructedType {
		callee, selected, resolveErr := v.callSignature(f, call, read, member)
		if resolveErr != nil {
			return nil, resolveErr
		}
		// Choose by the declared source, never by which worklist fact arrives first.
		if selected.BuiltinMethod {
			p := v.projection(read)
			t, err = v.projectLibraryCall(f, call, selected.Receiver, p, func(c types.LibraryCall) (ir.Type, error) { return c.InferArgument(p, site.Slot) })
		} else if ref := commonSignature(callee); ref.IsDeclaration() {
			t, err = v.inferCallArgument(site, ref, callee.Confidence, read)
		}
	}
	if err != nil || !t.Known() {
		return nil, err
	}
	return ir.TypeSet{t}, nil
}

// +spec=Infer T[K] at the original call only when a consumer needs the
// result operand. The callback body cannot supply its own input.
// +link=component://docs/languages.md#声明环境
func (v *valueResolver) indexedResultArgument(f ir.Facts, call ir.ValueExpr, read inference.ReadType) (ir.Type, error) {
	args := f.Values.Arguments[call.Application]
	if call.Spread || len(args) != 2 {
		return ir.Type{}, nil
	}
	key := f.Values.StringArguments[args[1]]
	if key == "" {
		return ir.Type{}, nil
	}
	// A namespace is a table of exports, not an object with a value type.
	if owner := f.Values.Values[args[0]]; owner.Op == ir.ValueName {
		targets, state, err := v.useImportTargets(f, key, owner.Name, args[0], valueDeclarations)
		if err != nil {
			return ir.Type{}, err
		}
		if state != ir.NotApplicable {
			if len(targets) != 1 || !targets[0].IsDeclaration() {
				return ir.Type{}, nil
			}
			target := targets[0]
			if !v.files[target.Path].Declarations[target.Declaration].IsCallable() {
				return ir.Type{}, nil
			}
			return v.functionType(target, nil), nil
		}
	}
	constraints := []ir.InferenceConstraint{{Argument: 0, Path: []ir.TypeProjection{{Property: key}}}}
	return v.projection(read).InferArgument(f.Path, args, constraints)
}

// +spec=A supplied input or expected result owns its slot even if the
// solver has no proof yet. Only absence of inference sources permits a default.
// +link=component://docs/analysis.md#泛型默认实参
func (v *valueResolver) inferCallArgument(site ir.ExpressionKey, ref ir.Ref, confidence ir.Confidence, read inference.ReadType) (ir.Type, error) {
	sig, ready, err := v.signature(ref, inputConstraints, read)
	if err != nil || !ready {
		return ir.Type{}, err
	}
	flow := v.files[site.Path].Values
	operands := flow.Arguments[site.Span]
	spread := flow.Values[site.Span].Spread
	inputs := sig.InferenceConstraints[site.Slot]
	if !spread {
		// Constraints are collected in parameter order. Omitted trailing
		// parameters do not compete with a supplied argument.
		for len(inputs) > 0 && inputs[len(inputs)-1].Argument >= len(operands) {
			inputs = inputs[:len(inputs)-1]
		}
	}
	if len(inputs) > 0 {
		return v.projection(read).InferArgument(site.Path, operands, inputs)
	}
	if flow.Contexts[site.Span].Kind != 0 {
		output, ready, err := v.signature(ref, outputConstraints, read)
		if err != nil || !ready {
			return ir.Type{}, err
		}
		constraints := output.ResultConstraints[site.Slot]
		if result := output.Result(); result.Expression != nil && result.Expression.Operator == ir.MemberType {
			var err error
			constraints, err = v.indexedResultConstraints(ref, site.Slot, result, read)
			if err != nil {
				return ir.Type{}, err
			}
		}
		if len(constraints) > 0 {
			t, err := v.projection(read).InferResult(ir.ExpectedTypeKey(site.Path, site.Span), constraints)
			t.Confidence = t.Confidence.Weaker(confidence)
			return t, err
		}
	}
	f := v.files[ref.Path]
	if flow.Values[site.Span].Op == ir.ConstructedType {
		ref = ir.DeclarationRef(ref.Path, f.Declarations[ref.Declaration].Parent)
	}
	name := f.Declarations[ref.Declaration].NameSpan
	if spread || f.Values == nil || site.Slot >= len(f.Values.TypeDefaults[name]) {
		return ir.Type{}, nil
	}
	def := f.Values.TypeDefaults[name][site.Slot]
	if def.Template.Op == 0 {
		return ir.Type{}, nil
	}
	for _, i := range def.Inputs {
		if i >= len(operands) {
			break
		}
		// An unannotated callback consumes contextual parameter types.
		// A typed callback or another input can instead constrain the slot.
		param := sig.Parameter(i)
		if at := param.Structural; at.Path != "" && flow.Contexts[operands[i]].ImplicitParameters {
			if _, fn := v.files[at.Path].Values.Results[at.Span]; fn {
				continue
			}
		}
		return ir.Type{}, nil
	}
	frame := v.substitution(ref, ir.SourceLocation{Path: site.Path, Span: site.Span})
	return types.DefaultArgument(frame, site.Slot, func(key ir.ExpressionKey) (ir.Type, error) { return v.readType(key, read) }, v.graph.Values.Charge)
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
	sig, _, err := v.signature(pattern.Symbol.Anchor, parameterTypes, read)
	if err != nil {
		return nil, err
	}
	params := sig.Parameters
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
