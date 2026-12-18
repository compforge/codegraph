package module

import (
	"slices"

	"github.com/compforge/codegraph/internal/analysis/inference"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// Only a parameter bound by this signature can be inferred at its call.
// Resolve aliases in their declaration environment and cut recursive paths
// at a repeated application, without discarding independent arguments.
// +link=component://docs/analysis.md#泛型实参推导
func (v *valueResolver) collectInferenceConstraints(sig *ir.Signature, owner ir.SourceLocation) error {
	active := map[ir.SourceLocation]bool{}
	var path []ir.TypeProjection
	var callback bool
	var visit func(int, ir.Type) error
	visit = func(index int, t ir.Type) error {
		if len(t.Filters) != 0 {
			return nil
		}
		if t.Parameter.Owner == owner {
			if err := v.graph.Values.Charge(1 + len(path)); err != nil {
				return err
			}
			if sig.InferenceConstraints == nil {
				sig.InferenceConstraints = map[int][]ir.InferenceConstraint{}
			}
			slot := t.Parameter.Slot
			sig.InferenceConstraints[slot] = append(sig.InferenceConstraints[slot], ir.InferenceConstraint{Argument: index, CallbackResult: callback, Path: slices.Clone(path), Layers: t.Layers})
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
			if result, ok := f.Values.Results[site.Span]; ok && !callback && len(path) == 0 && len(t.Layers) == 0 {
				operand, err := v.declared(f, result, nil)
				if err != nil {
					return err
				}
				operand, err = v.instantiate(operand, t.Bindings, nil)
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
			operand, err := v.declared(f, expr, nil)
			if err != nil {
				return err
			}
			operand, err = v.instantiate(operand, t.Bindings, nil)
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
	return nil
}

// Type arguments and contextually typed callbacks use the same pre-dispatch
// callee. Neither can depend on a published call edge.
func (v *valueResolver) callBinding(f ir.Facts, call ir.ValueExpr, member inference.ReadMember) (bindingTarget, ir.Type) {
	targets := v.directCallees(f, call)
	if len(targets) == 1 {
		return targets[0], ir.Type{}
	}
	if len(targets) == 0 && call.Op == ir.MethodResult {
		selected := selectUse(v.files, member(memberKey(f, call)), pkg.Calls)
		if len(selected.Parts) == 0 && len(selected.Members) == 1 {
			return selected.Members[0].BindingTarget, selected.Receiver
		}
		return bindingTarget{}, selected.Receiver
	}
	return bindingTarget{}, ir.Type{}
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
	} else if operands := f.Values.Arguments[site.Span]; len(operands) != 0 {
		call := f.Values.Values[site.Span]
		target, receiver := v.callBinding(f, call, member)
		signature := v.graph.Signatures[target.Ref]
		if model, ok := v.libraryMethod(receiver, call.Name); ok {
			signature = model.Signature
		}
		constraints := signature.InferenceConstraints[site.Slot]
		t, err = v.projection(read).InferArgument(site.Path, operands, constraints)
	}
	if err != nil || !t.Known() {
		return nil, err
	}
	return ir.TypeSet{t}, nil
}
