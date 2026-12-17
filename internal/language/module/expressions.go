package module

import (
	"context"

	"github.com/compforge/codegraph/internal/semantic"
	"github.com/compforge/codegraph/pkg"
)

// +spec=Materialize receiver and annotation types before binding references. Only
// operands reachable from selected uses participate in the fixed point.
// +link=component://docs/compiler.md
func (r Rules) Expressions(ctx context.Context, g *semantic.Graph, paths []string, limit int) error {
	ns := &NamespaceIndex{g.Index, r.Policy}
	v := valueResolver{moduleBinder: moduleBinder{ctx, g.Scope.Files, limit, ns}, graph: g}
	for _, path := range paths {
		f := g.Scope.Files[path]
		solve := func(span semantic.Span) error {
			return g.Values.Solve(ctx, semantic.ExpressionKey{Path: path, Span: span}, v.infer)
		}
		for site := range g.Flow[path].Operands {
			if err := solve(site); err != nil {
				return err
			}
		}
		if f.Values == nil {
			continue
		}
		solveReceiver := func(token semantic.Span) error {
			span, ok := f.MemberReceivers[token]
			if !ok {
				return nil
			}
			if _, ok := f.Values.Values[span]; !ok {
				if _, callback := f.Values.Callbacks[span]; !callback {
					return nil
				}
			}
			return solve(span)
		}
		for _, i := range g.MemberUses[path] {
			if err := solveReceiver(f.References[i].Span); err != nil {
				return err
			}
		}
		for call := range f.CandidateCalls {
			if err := solveReceiver(call.NameSpan); err != nil {
				return err
			}
			for _, hint := range call.Targets {
				if hint.Annotation.End > hint.Annotation.Start {
					if err := solve(hint.Annotation); err != nil {
						return err
					}
				}
			}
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
func (v *valueResolver) infer(site semantic.ExpressionKey, read semantic.ReadType) (semantic.TypeSet, error) {
	f := v.files[site.Path]
	expr, guard := v.graph.Flow[site.Path].Operands[site.Span]
	if !guard {
		if f.Values == nil {
			return nil, nil
		}
		expr = f.Values.Values[site.Span]
		if callback, ok := f.Values.Callbacks[site.Span]; ok && expr.Op == 0 {
			return v.callbackType(f, callback, read)
		}
	}
	var input semantic.Type
	switch expr.Op {
	case semantic.ValueName:
		b := v.graph.Names[semantic.SourceLocation{Path: f.Path, Span: site.Span}]
		if len(b.Targets) == 1 && b.Targets[0].IsDeclaration() {
			target := b.Targets[0]
			if v.files[target.Path].Declarations[target.Declaration].Kind == "class" {
				return semantic.TypeSet{v.classType(target)}, nil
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
		// +spec=A branch with no proof cannot be discarded. A common receiver
		// requires both branches to resolve to the same type.
		// +link=component://docs/compiler.md#固定点求解
		left := read(semantic.ExpressionKey{Path: site.Path, Span: expr.Input})
		right := read(semantic.ExpressionKey{Path: site.Path, Span: expr.Alternative})
		if len(left) != 1 || len(right) != 1 || !left[0].SameType(right[0]) {
			return nil, nil
		}
		common := left[0]
		common.Confidence = common.Confidence.Weaker(right[0].Confidence).Weaker(semantic.Constrained)
		return semantic.TypeSet{common}, nil
	case semantic.AliasValue, semantic.ElementValue, semantic.MemberValue, semantic.MethodResult, semantic.AwaitValue, semantic.ContextualElement:
		inputs := read(semantic.ExpressionKey{Path: site.Path, Span: expr.Input})
		if len(inputs) == 0 && expr.Op == semantic.MemberValue {
			return v.importedClass(f, expr)
		}
		if len(inputs) != 1 {
			return nil, nil
		}
		input = inputs[0]
	}
	t, err := v.apply(f, expr, input, read)
	if err != nil || !t.Symbol.Anchor.IsDeclaration() && t.Structural.Path == "" {
		return nil, err
	}
	return semantic.TypeSet{t}, nil
}

// A module namespace has no instance type. A statically selected export
// can still supply a class value, including a destructured dynamic import.
func (v *valueResolver) importedClass(f semantic.Facts, expr semantic.ValueExpr) (semantic.TypeSet, error) {
	var targets []bindingTarget
	var err error
	if item, ok := f.Lexical.InlineImport(expr.Selector); ok {
		targets, _, err = v.itemTargets(item.Ref(f.Path), expr.Name, false, valueDeclarations)
	} else if base := f.Values.Values[expr.Input]; base.Op == semantic.ValueName {
		var binding semantic.NameBinding
		binding, err = v.resolveName(f, expr.Name, base.Name, expr.Input, valueDeclarations)
		targets = binding.Targets
	}
	if err != nil || len(targets) != 1 || !targets[0].IsDeclaration() || v.files[targets[0].Path].Declarations[targets[0].Declaration].Kind != "class" {
		return nil, err
	}
	return semantic.TypeSet{v.classType(targets[0])}, nil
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

func (v *valueResolver) apply(f semantic.Facts, expr semantic.ValueExpr, input semantic.Type, read semantic.ReadType) (semantic.Type, error) {
	switch expr.Op {
	case semantic.NamedType, semantic.ObjectType, semantic.ConstructedType:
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
		return v.methodResult(f, input, expr, read)
	case semantic.CallResult:
		targets := v.graph.Callables[semantic.SourceLocation{Path: f.Path, Span: expr.Input}].Targets
		return v.resultType(targets, expr.Op, read)
	case semantic.MemberValue:
		matches, err := v.selectMember(semantic.SourceLocation{Path: f.Path, Span: expr.Selector}, input, expr.Name)
		if err != nil {
			return semantic.Type{}, err
		}
		return v.resultType(memberBindings(v.files, matches, pkg.Reads), expr.Op, read)
	}
	return semantic.Type{}, nil
}

func (v *valueResolver) methodResult(f semantic.Facts, input semantic.Type, expr semantic.ValueExpr, read semantic.ReadType) (semantic.Type, error) {
	if wrappedBy(input, semantic.ArrayLayer) {
		input.Confidence = input.Confidence.Weaker(semantic.Constrained)
		switch expr.ArrayResult {
		case semantic.AliasValue:
			return input, nil
		case semantic.ElementValue:
			return element(input), nil
		}
	}
	matches, err := v.selectMember(semantic.SourceLocation{Path: f.Path, Span: expr.Selector}, input, expr.Name)
	if err != nil || len(matches) != 1 {
		return semantic.Type{}, err
	}
	target := matches[0].BindingTarget
	if d := v.files[target.Path].Declarations[target.Declaration]; d.Kind != "method" || accessor(d) != "" {
		return semantic.Type{}, nil
	}
	// An annotated method describes the return contract, not runtime dispatch.
	target.Confidence = target.Confidence.Weaker(semantic.Constrained)
	return v.resultType([]bindingTarget{target}, expr.Op, read)
}

func (v *valueResolver) resultType(targets []bindingTarget, op semantic.ValueOp, read semantic.ReadType) (semantic.Type, error) {
	if len(targets) != 1 || !targets[0].IsDeclaration() {
		return semantic.Type{}, nil
	}
	target := targets[0]
	owner := v.files[target.Path]
	if owner.Values == nil {
		return semantic.Type{}, nil
	}
	at := owner.Declarations[target.Declaration].NameSpan
	if op == semantic.CallResult || op == semantic.MethodResult || accessor(owner.Declarations[target.Declaration]) == "get" {
		results := v.graph.Signatures[target.Ref].Results
		if len(results) != 1 {
			return semantic.Type{}, nil
		}
		t := results[0]
		t.Confidence = t.Confidence.Weaker(target.Confidence)
		return t, nil
	}
	t, err := v.declared(owner, owner.Values.Values[at], read)
	t.Confidence = t.Confidence.Weaker(target.Confidence)
	return t, err
}
