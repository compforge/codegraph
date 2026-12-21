package module

import (
	"slices"

	"github.com/compforge/codegraph/internal/analysis/types"
	"github.com/compforge/codegraph/internal/ir"
)

// +spec=A boolean predicate needs a positive branch. A return guard
// instead needs an assertion signature selecting that exact argument.
// +link=component://docs/languages.md#联合类型的条件收窄
func (v *valueResolver) bindPredicate(f ir.Facts, guard *ir.Guard) (bool, error) {
	site := guard.Operand
	if guard.AfterCall != nil {
		site = guard.AfterCall.Call
	} else if !guard.Positive {
		return false, nil
	}
	flow := f.Values
	call := flow.Values[site]
	decl, test, ok := v.predicate(ir.SourceLocation{Path: f.Path, Span: call.Input})
	args := flow.Arguments[site]
	if !ok || test.Parameter >= len(args) {
		return false, nil
	}
	if after := guard.AfterCall; after != nil {
		// An inferred value alias does not declare an assertion signature.
		_, indirect := f.Lexical.FlowVariable(call.Name, call.Input)
		if indirect || test.Kind == ir.TypeTest || test.Parameter != after.Slot {
			return false, nil
		}
	} else if test.Kind != ir.TypeTest {
		return false, nil
	}
	// Later arguments must not replace the tested storage.
	for _, later := range args[test.Parameter+1:] {
		expr := flow.Values[later]
		if expr.Op != ir.ValueName && expr.Literal == nil {
			return false, nil
		}
	}
	if test.Kind == ir.Truthiness {
		guard.AfterCall = nil
		if guard.Kind == ir.TypeTest {
			return v.bindPredicate(f, guard)
		}
		return true, nil
	}
	at := args[test.Parameter]
	arg := flow.Values[at]
	if arg.Op != ir.ValueName {
		return false, nil
	}
	variable, ok := f.Lexical.FlowVariable(arg.Name, at)
	if !ok {
		return false, nil
	}
	t, err := v.assertedType(decl, test)
	if err != nil || !t.Known() || t.IsUnknown() {
		return false, err
	}
	if keep, err := v.moreSpecificReceiver(ir.SourceLocation{Path: f.Path, Span: at}, t); err != nil || keep {
		return false, err
	}
	*guard = ir.Guard{Variable: variable, Operand: site, Predicate: ir.Predicate{Kind: test.Kind, Positive: true, Target: &t}}
	return true, nil
}

// A test for a base class cannot replace an override on a declared subclass.
func (v *valueResolver) moreSpecificReceiver(at ir.SourceLocation, target ir.Type) (bool, error) {
	base := target.Symbol.Anchor
	binding := v.graph.Names[at].ValueSite
	if !base.IsDeclaration() || len(target.Layers) != 0 || binding.Path == "" {
		return false, nil
	}
	original, err := v.writtenType(ir.DeclarationTypeKey(binding.Path, binding.Span))
	ref := original.Symbol.Anchor
	if err != nil || !ref.IsDeclaration() || len(original.Layers) != 0 {
		return false, err
	}
	path, err := v.graph.Hierarchy.BasePath(v.ctx, ref, base, v.graph.Values.Charge)
	return len(path) > 0, err
}

// +spec=Apply predicates only to the tested lexical root and receiver path.
// +link=component://docs/analysis.md#控制流与类型收窄
func (v *valueResolver) narrow(site ir.ExpressionKey, t ir.Type) (ir.Type, error) {
	flow := v.files[site.Path].Values
	if flow == nil {
		return t, nil
	}
	root, path := flow.AccessPath(site.Span)
	conditions := v.graph.Conditions[site.Path][root]
	if id := t.DeclarationID(); id != "" && len(conditions) != 0 {
		variants := v.graph.Scope.Resolution.TypeScriptDeclarations.Types[id].Variants
		if len(variants) != 0 && slices.ContainsFunc(conditions, func(p ir.Predicate) bool {
			return p.Kind == ir.LiteralMatch && p.Member != "" && p.Path == path
		}) {
			if err := v.graph.Values.Charge(len(variants)); err != nil {
				return ir.Type{}, err
			}
			t = declarationUnion(t, variants)
		}
	}
	rule := types.Refinement{Library: v.library, Values: &v.graph.Values, Domain: v.memberDomain, Properties: v.properties, Runtime: v.runtimeKinds}
	return rule.Apply(t, path, conditions)
}

// +spec=Expand an external union only at a guarded load. Keep the
// original member filters and nullability on the union as a whole.
// +link=component://docs/languages.md#声明环境
func declarationUnion(t ir.Type, variants []string) ir.Type {
	parts := make([]ir.Type, len(variants))
	for i, id := range variants {
		parts[i] = ir.Type{Intrinsic: ir.DeclaredIntrinsic(id), Confidence: ir.Constrained}
	}
	union := types.Compose(ir.Union, parts)
	union.MemberRules, union.Nullable, union.Confidence = t.MemberRules, t.Nullable, t.Confidence
	return union
}

// Retain uncertain shapes. Callable interfaces can also carry fields.
func (v *valueResolver) runtimeKinds(t ir.Type) ir.RuntimeKinds {
	if ref := t.Symbol.Anchor; ref.IsDeclaration() {
		d := v.files[ref.Path].Declarations[ref.Declaration]
		switch d.Kind {
		case "function", "method":
			return ir.MayBeFunction
		case "class":
			return ir.MayBeObject
		case "interface":
			return ir.MayBeObject | ir.MayBeFunction | ir.MayBeArray
		}
	}
	if site := t.Structural; site.Path != "" {
		values := v.files[site.Path].Values
		if _, ok := values.Results[site.Span]; ok {
			return ir.MayBeFunction
		}
		if _, ok := values.Literals[site.Span]; ok {
			return ir.MayBeObject
		}
		return ir.MayBeObject | ir.MayBeFunction | ir.MayBeArray
	}
	if model := v.library.Types[t.Intrinsic]; model.Closed || model.Constructor != nil {
		return ir.MayBeObject
	}
	return ir.MayBePresent
}

func (v *valueResolver) shapeSite(t ir.Type) ir.ExpressionKey {
	key := t.Structural
	if ref := t.Symbol.Anchor; ref.IsDeclaration() {
		key.Path = ref.Path
		key.Span = v.files[ref.Path].Declarations[ref.Declaration].NameSpan
	}
	return key
}

func (v *valueResolver) directProperties(t ir.Type) map[string]bool {
	if model := v.library.Types[t.Intrinsic]; len(t.Layers) == 0 && model.Closed {
		fields := model.Properties
		props := make(map[string]bool, len(fields))
		for name := range fields {
			props[name] = true
		}
		return props
	}
	key := v.shapeSite(t)
	if flow := v.files[key.Path].Values; flow != nil && len(flow.PropertyBases[key.Span]) == 0 {
		return flow.Properties[key.Span]
	}
	return nil
}

func (v *valueResolver) memberDomain(t ir.Type, member string) ([]ir.Literal, error) {
	if id := t.DeclarationID(); id != "" {
		shape := v.graph.Scope.Resolution.TypeScriptDeclarations.Types[id]
		if value, ok := shape.Literals[member]; ok {
			return []ir.Literal{{Kind: shape.Properties[member], Value: value}}, nil
		}
	}
	if _, _, field := v.libraryMember(t, member); field != nil {
		return types.LiteralDomain(*field, v.graph.Values.Charge)
	}
	if site := t.Structural; site.Path != "" {
		flow := v.files[site.Path].Values
		if obj, ok := flow.Literals[site.Span]; ok {
			field := obj.Fields[member]
			if field.AfterSpreads == len(obj.Spreads) {
				if lit := flow.Values[field.Value].Literal; lit != nil {
					return []ir.Literal{*lit}, nil
				}
			}
			return nil, nil
		}
	}
	matches, err := v.lookupMembers(t, member)
	if err != nil || len(matches) != 1 {
		return nil, err
	}
	ref := matches[0].Ref
	f := v.files[ref.Path]
	d := f.Declarations[ref.Declaration]
	if f.Values == nil || !t.Presence.Required(!f.Values.Values[d.NameSpan].Optional) {
		return nil, nil
	}
	field, err := v.writtenType(ir.DeclarationTypeKey(ref.Path, d.NameSpan))
	if err != nil || !field.Known() {
		return nil, err
	}
	frames, err := v.receiverBindings(t, ref)
	if err != nil {
		return nil, err
	}
	field, err = types.Substitute(field, frames, v.writtenType, v.graph.Values.Charge)
	if err != nil {
		return nil, err
	}
	p := types.Projection{Read: v.writtenType, Charge: v.graph.Values.Charge}
	return p.TagDomain(field)
}
