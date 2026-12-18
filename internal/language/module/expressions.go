package module

import (
	"context"

	"github.com/compforge/codegraph/internal/semantic"
	"github.com/compforge/codegraph/pkg"
)

func (r Rules) values(ctx context.Context, g *semantic.Graph, limit int) *valueResolver {
	return &valueResolver{moduleBinder: moduleBinder{ctx, g.Scope.Files, limit, &NamespaceIndex{g.Index, r.Policy}}, graph: g}
}

func (v *valueResolver) inference() semantic.Inference {
	return semantic.Inference{
		Values: &v.graph.Values, Selections: v.graph.Selections,
		Expression: v.infer, Member: v.lookupMembers,
	}
}

func (r Rules) GuardOperands(ctx context.Context, g *semantic.Graph, paths []string, limit int) error {
	inference := r.values(ctx, g, limit).inference()
	for _, path := range paths {
		for site := range g.Flow[path].Operands {
			if err := inference.Solve(ctx, semantic.ExpressionKey{Path: path, Span: site}); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}

// +spec=Only selected uses and annotations seed joint inference. A selector
// and its enclosing expression share the same receiver proof at the use.
// +link=component://docs/compiler.md#固定点求解
func (r Rules) Inference(ctx context.Context, g *semantic.Graph, paths []string, limit int) error {
	inference := r.values(ctx, g, limit).inference()
	for _, path := range paths {
		f := g.Scope.Files[path]
		if f.Values == nil && len(g.Narrowed[path]) == 0 {
			continue
		}
		var roots []semantic.MemberKey
		demand := func(token semantic.Span, name string) {
			span, ok := f.MemberReceivers[token]
			if !ok {
				return
			}
			if _, narrowed := g.Narrowed[path][span]; !narrowed && !f.Values.HasOperand(span) {
				return
			}
			roots = append(roots, semantic.MemberKey{Receiver: semantic.ExpressionKey{Path: path, Span: span}, Selector: token, Name: name})
		}
		for _, i := range g.MemberUses[path] {
			ref := f.References[i]
			demand(ref.Span, ref.Name)
		}
		for call := range f.CandidateCalls {
			demand(call.NameSpan, call.Name)
			for _, hint := range call.Targets {
				if hint.Annotation.End > hint.Annotation.Start {
					if err := inference.Solve(ctx, semantic.ExpressionKey{Path: path, Span: hint.Annotation}); err != nil {
						return err
					}
				}
			}
		}
		if err := inference.SolveMembers(ctx, roots); err != nil {
			return err
		}
	}
	return ctx.Err()
}

type valueResolver struct {
	moduleBinder
	graph *semantic.Graph
}

// Both annotated call receivers and member reads ask for the type at
// the source of the expression. The shared worklist records dependencies.
func (v *valueResolver) infer(site semantic.ExpressionKey, read semantic.ReadType, member semantic.ReadMember) (semantic.TypeSet, error) {
	switch site.Role {
	case semantic.ExpectedType:
		f := v.files[site.Path]
		return v.expectedType(f, f.Values.Contexts[site.Span], read, member)
	case semantic.FunctionResult:
		fn := v.graph.Flow[site.Path].Functions[site.Span]
		return v.joinValueTypes(site.Path, fn.Returns, fn.Async, read)
	}
	if t := v.graph.Narrowed[site.Path][site.Span].Instance; t.Known() {
		return semantic.TypeSet{t}, nil
	}
	types, err := v.inferValue(site, read, member)
	if err != nil || len(types) != 1 || types[0].Compound == nil || len(v.graph.Narrowed[site.Path]) == 0 {
		return types, err
	}
	return v.narrow(site, types[0])
}

func (v *valueResolver) inferValue(site semantic.ExpressionKey, read semantic.ReadType, member semantic.ReadMember) (semantic.TypeSet, error) {
	f := v.files[site.Path]
	expr, guard := v.graph.Flow[site.Path].Operands[site.Span]
	if !guard {
		if f.Values == nil {
			return nil, nil
		}
		expr = f.Values.Values[site.Span]
		if _, ok := f.Values.Contexts[site.Span]; ok && expr.Op == 0 {
			return read(semantic.ExpectedTypeKey(site.Path, site.Span)), nil
		}
	}
	// Namespace imports have no instance type to propagate.
	if expr.Op == semantic.MethodResult || expr.Op == semantic.CallResult {
		if targets := v.directCallees(f, expr); len(targets) != 0 {
			t, err := v.resultType(targets, semantic.Type{}, semantic.CallResult, read)
			if err != nil || !t.Known() {
				return nil, err
			}
			return semantic.TypeSet{t}, nil
		}
	}
	var input semantic.Type
	switch expr.Op {
	case semantic.ValueName:
		b := v.graph.Names[semantic.SourceLocation{Path: f.Path, Span: site.Span}]
		if len(b.Targets) == 1 && b.Targets[0].IsDeclaration() {
			target := b.Targets[0]
			if t, ok := v.staticType(target); ok {
				return semantic.TypeSet{t}, nil
			}
		}
		if b.Local.End == 0 {
			return nil, nil
		}
		return read(semantic.ExpressionKey{Path: site.Path, Span: b.Local}), nil
	case semantic.InstanceType:
		classes := read(semantic.ExpressionKey{Path: site.Path, Span: expr.Input})
		if len(classes) != 1 || !wrappedBy(classes[0], semantic.ClassValueLayer) {
			return nil, nil
		}
		instance := classes[0]
		instance.Layers = expr.Layers
		instance.Filters = expr.Filters
		instance.Confidence = instance.Confidence.Weaker(semantic.Constrained)
		return semantic.TypeSet{instance}, nil
	case semantic.ChoiceValue:
		return v.joinValueTypes(site.Path, []semantic.Span{expr.Input, expr.Alternative}, false, read)
	case semantic.AliasValue, semantic.ElementValue, semantic.MemberValue, semantic.MethodResult, semantic.AwaitValue, semantic.ContextualElement:
		inputs := read(semantic.ExpressionKey{Path: site.Path, Span: expr.Input})
		if len(inputs) == 0 && expr.Op == semantic.MemberValue {
			return v.importedValue(f, expr)
		}
		if len(inputs) != 1 {
			return nil, nil
		}
		input = inputs[0]
	}
	t, err := v.apply(f, expr, input, read, member)
	if err != nil || !t.Known() {
		return nil, err
	}
	return semantic.TypeSet{t}, nil
}

// A module namespace has no instance type. A statically selected export
// can still supply a class or enum value, including a destructured dynamic import.
func (v *valueResolver) importedValue(f semantic.Facts, expr semantic.ValueExpr) (semantic.TypeSet, error) {
	var targets []bindingTarget
	var err error
	if item, ok := f.Lexical.InlineImport(expr.Selector); ok {
		targets, _, err = v.itemTargets(item.Ref(f.Path), expr.Name, false, valueDeclarations)
	} else if base := f.Values.Values[expr.Input]; base.Op == semantic.ValueName {
		var binding semantic.NameBinding
		binding, err = v.resolveName(f, expr.Name, base.Name, expr.Input, valueDeclarations)
		targets = binding.Targets
	}
	if err != nil || len(targets) != 1 || !targets[0].IsDeclaration() {
		return nil, err
	}
	if t, ok := v.staticType(targets[0]); ok {
		return semantic.TypeSet{t}, nil
	}
	return nil, nil
}

func wrappedBy(t semantic.Type, layer semantic.TypeLayer) bool {
	return len(t.Layers) > 0 && t.Layers[0] == layer
}

func element(t semantic.Type) semantic.Type {
	if !wrappedBy(t, semantic.ArrayLayer) {
		return semantic.Type{}
	}
	t.Layers = t.Layers[1:]
	return t
}

func (v *valueResolver) apply(f semantic.Facts, expr semantic.ValueExpr, input semantic.Type, read semantic.ReadType, member semantic.ReadMember) (semantic.Type, error) {
	switch expr.Op {
	case semantic.NamedType, semantic.ObjectType, semantic.FunctionType, semantic.ConstructedType, semantic.CompoundType:
		return v.declared(f, expr, read)
	case semantic.ReceiverValue:
		owner := semantic.EnclosingDeclaration(f, expr.Input)
		if owner < 0 || f.Declarations[owner].Kind != "class" || f.Declarations[owner].NameSpan != expr.Input {
			return semantic.Type{}, nil
		}
		class := semantic.DeclarationRef(f.Path, owner)
		return semantic.Type{Symbol: v.namespaces.SymbolOf(class).ID, Confidence: semantic.Constrained, Layers: expr.Layers}, nil
	case semantic.AliasValue:
		if expr.Nullable {
			input.Confidence = input.Confidence.Weaker(semantic.Constrained)
		}
		return input, nil
	case semantic.ElementValue, semantic.ContextualElement:
		t := element(input)
		if expr.Op == semantic.ContextualElement {
			t.Confidence = t.Confidence.Weaker(semantic.Constrained)
		}
		return t, nil
	case semantic.AwaitValue:
		if !wrappedBy(input, semantic.PromiseLayer) {
			return semantic.Type{}, nil
		}
		for wrappedBy(input, semantic.PromiseLayer) {
			input.Layers = input.Layers[1:]
		}
		return input, nil
	case semantic.MethodResult:
		return v.methodResult(f, input, expr, read, member)
	case semantic.MemberValue:
		return v.memberResult(selectUse(v.files, member(memberKey(f, expr)), pkg.Reads), expr.Op, read)
	}
	return semantic.Type{}, nil
}

// A namespace-qualified function has member syntax but a direct import
// binding. Instance calls require receiver selection instead.
func (v *valueResolver) directCallees(f semantic.Facts, expr semantic.ValueExpr) []bindingTarget {
	at := expr.Input
	if expr.Op == semantic.MethodResult {
		at = expr.Selector
	}
	b := v.graph.Callables[semantic.SourceLocation{Path: f.Path, Span: at}]
	if expr.Op == semantic.CallResult || b.Basis == "imported_binding" {
		return b.Targets
	}
	return nil
}

func memberKey(f semantic.Facts, expr semantic.ValueExpr) semantic.MemberKey {
	return semantic.MemberKey{Receiver: semantic.ExpressionKey{Path: f.Path, Span: expr.Input}, Selector: expr.Selector, Name: expr.Name}
}

func (v *valueResolver) methodResult(f semantic.Facts, input semantic.Type, expr semantic.ValueExpr, read semantic.ReadType, member semantic.ReadMember) (semantic.Type, error) {
	if wrappedBy(input, semantic.ArrayLayer) {
		input.Confidence = input.Confidence.Weaker(semantic.Constrained)
		switch expr.ArrayResult {
		case semantic.AliasValue:
			return input, nil
		case semantic.ElementValue:
			return element(input), nil
		}
	}
	return v.memberResult(selectUse(v.files, member(memberKey(f, expr)), pkg.Calls), expr.Op, read)
}

// +spec=Preserve the operator across a member chain. If a contributing
// declaration has no result proof, its sibling cannot stand in for it.
// +link=component://docs/languages.md
func (v *valueResolver) memberResult(selected semantic.Selection, op semantic.ValueOp, read semantic.ReadType) (semantic.Type, error) {
	if len(selected.Parts) == 0 {
		if len(selected.Members) != 1 {
			return semantic.Type{}, nil
		}
		return v.resultType([]bindingTarget{selected.Members[0].BindingTarget}, selected.Receiver, op, read)
	}
	parts := make([]semantic.Type, 0, len(selected.Parts))
	for _, part := range selected.Parts {
		t, err := v.memberResult(part, op, read)
		if err != nil || !t.Known() {
			return semantic.Type{}, err
		}
		parts = append(parts, t)
	}
	if len(parts) == 1 {
		return parts[0], nil
	}
	return compoundType(selected.Receiver.Compound.Kind, parts), nil
}

func (v *valueResolver) resultType(targets []bindingTarget, receiver semantic.Type, op semantic.ValueOp, read semantic.ReadType) (semantic.Type, error) {
	if len(targets) != 1 || !targets[0].IsDeclaration() {
		return semantic.Type{}, nil
	}
	target := targets[0]
	owner := v.files[target.Path]
	if owner.Values == nil {
		return semantic.Type{}, nil
	}
	d := owner.Declarations[target.Declaration]
	annotation := owner.Values.Values[d.NameSpan]
	var t semantic.Type
	var err error
	if op == semantic.CallResult || op == semantic.MethodResult || accessor(d) == "get" {
		results := v.graph.Signatures[target.Ref].Results
		if len(results) == 1 {
			t = results[0]
			annotation = owner.Values.Results[d.NameSpan]
		} else {
			if _, ok := v.graph.Flow[target.Path].Functions[d.NameSpan]; !ok {
				return semantic.Type{}, nil
			}
			types := read(semantic.ResultKey(target.Path, d.NameSpan))
			if len(types) != 1 {
				return semantic.Type{}, nil
			}
			result := types[0]
			result.Confidence = result.Confidence.Weaker(target.Confidence)
			return result, nil
		}
	} else {
		t, err = v.declared(owner, annotation, read)
	}
	if err == nil && receiver.Symbol.Anchor.IsDeclaration() && !t.Known() {
		t, err = v.memberArgument(receiver, target.Ref, annotation, read)
	}
	t.Confidence = t.Confidence.Weaker(target.Confidence)
	return t, err
}
