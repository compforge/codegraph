package module

import (
	"context"
	"slices"

	"github.com/compforge/codegraph/internal/semantic"
	"github.com/compforge/codegraph/pkg"
)

// +spec=Materialize receiver and annotation types before binding references. Only
// operands reachable from selected uses participate in the fixed point.
// +link=component://docs/compiler.md
func (r Rules) Values(ctx context.Context, g *semantic.Graph, paths []string, limit int) error {
	ns := &NamespaceIndex{g.Index, r.Policy}
	v := valueResolver{moduleBinder: moduleBinder{ctx, g.Scope.Files, limit, ns}, members: g.Hierarchy}
	for _, path := range paths {
		f := g.Scope.Files[path]
		if f.Values == nil {
			continue
		}
		solve := func(span semantic.Span) error {
			return g.Values.Solve(ctx, semantic.ExpressionKey{Path: path, Span: span}, v.infer)
		}
		for _, ref := range f.CandidateReferences {
			if span, ok := f.MemberReceivers[ref.Span]; ok {
				if err := solve(span); err != nil {
					return err
				}
			}
		}
		for call := range f.CandidateCalls {
			if span, ok := f.MemberReceivers[call.NameSpan]; ok {
				if err := solve(span); err != nil {
					return err
				}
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
	members *semantic.TypeHierarchy
	read    semantic.ReadType
}

func (v *valueResolver) named(f semantic.Facts, name, qualifier string, at semantic.Span, search exportSearch) ([]bindingTarget, error) {
	local := name
	if qualifier != "" {
		local = qualifier
	}
	bs := f.Lexical.Lookup(local, at)
	if len(bs) == 1 && bs[0].Kind == "import" {
		targets, _, err := v.useImportTargets(f, name, qualifier, at, bs[0].Span, search)
		return targets, err
	}
	if qualifier != "" {
		return nil, nil
	}
	var targets []bindingTarget
	for _, b := range bs {
		if b.Target < 0 {
			return nil, nil
		}
		targets = append(targets, bindingTarget{Ref: semantic.DeclarationRef(f.Path, b.Target), Confidence: semantic.Exact})
	}
	return targets, nil
}

func (v *valueResolver) declared(f semantic.Facts, expr semantic.ValueExpr, read semantic.ReadType) (semantic.Type, error) {
	confidence := semantic.Exact
	if expr.Nullable || expr.Generic || len(expr.Filters) != 0 {
		confidence = semantic.Constrained
	}
	if expr.Op == semantic.ObjectType {
		return semantic.Type{Structural: semantic.ExpressionKey{Path: f.Path, Span: expr.Input}, Layers: expr.Layers, Filters: expr.Filters, Confidence: confidence}, nil
	}
	if expr.Op == semantic.ConstructedType {
		return v.classType(f, expr.Name, expr.Qualifier, expr.Input)
	}
	if expr.Op != semantic.NamedType {
		return semantic.Type{}, nil
	}
	if expr.Qualifier == "" && f.Lexical.TypeParameterAt(expr.Name, expr.Input) {
		return semantic.Type{}, nil
	}
	targets, err := v.named(f, expr.Name, expr.Qualifier, expr.Input, exportSearch{})
	if err != nil {
		return semantic.Type{}, err
	}
	var result semantic.Type
	for _, target := range targets {
		if !target.IsDeclaration() {
			return semantic.Type{}, nil
		}
		target.Confidence = target.Confidence.Weaker(confidence)
		d := v.files[target.Path].Declarations[target.Declaration]
		if d.Kind == "type_alias" && len(targets) == 1 {
			// Read the alias at its definition. Cyclic aliases have no seed.
			types := read(semantic.ExpressionKey{Path: target.Path, Span: d.NameSpan})
			if len(types) != 1 {
				return semantic.Type{}, nil
			}
			t := types[0]
			// Filtering the container itself says nothing about its elements.
			if len(expr.Filters) != 0 && len(t.Layers) != 0 {
				return semantic.Type{}, nil
			}
			t.Filters = slices.Concat(expr.Filters, t.Filters)
			t.Layers = slices.Concat(expr.Layers, t.Layers)
			t.Confidence = t.Confidence.Weaker(target.Confidence)
			return t, nil
		}
		if d.Kind != "interface" && d.Kind != "class" {
			return semantic.Type{}, nil
		}
		id := v.namespaces.SymbolOf(target.Ref).ID
		if result.Symbol.Anchor.IsDeclaration() && result.Symbol != id {
			return semantic.Type{}, nil
		}
		result.Symbol = id
		if expr.Generic && len(f.Values.TypeArguments[expr.Input]) != 0 {
			result.Application = semantic.ExpressionKey{Path: f.Path, Span: expr.Input}
		}
		result.Layers = expr.Layers
		result.Filters = expr.Filters
		result.Confidence = result.Confidence.Stronger(target.Confidence)
	}
	return result, nil
}

// +spec=A constructor and a static receiver require one class declaration reachable through value bindings.
// +link=component://docs/languages.md
func (v *valueResolver) classType(f semantic.Facts, name, qualifier string, at semantic.Span) (semantic.Type, error) {
	targets, err := v.named(f, name, qualifier, at, exportSearch{valuesOnly: true})
	if err != nil || len(targets) != 1 || !targets[0].IsDeclaration() {
		return semantic.Type{}, err
	}
	target := targets[0]
	if v.files[target.Path].Declarations[target.Declaration].Kind != "class" {
		return semantic.Type{}, nil
	}
	return semantic.Type{Symbol: v.namespaces.SymbolOf(target.Ref).ID, Confidence: target.Confidence.Weaker(semantic.Constrained)}, nil
}

func (v *valueResolver) classValue(f semantic.Facts, name, qualifier string, at semantic.Span) (semantic.TypeSet, error) {
	t, err := v.classType(f, name, qualifier, at)
	if err != nil || !t.Symbol.Anchor.IsDeclaration() {
		return nil, err
	}
	t.Layers = []semantic.TypeLayer{semantic.ClassValueLayer}
	return semantic.TypeSet{t}, nil
}

// Both annotated call receivers and member reads ask for the type at
// the source of the expression. The shared worklist records dependencies.
func (v *valueResolver) infer(site semantic.ExpressionKey, read semantic.ReadType) (semantic.TypeSet, error) {
	f := v.files[site.Path]
	if f.Values == nil {
		return nil, nil
	}
	expr := f.Values.Values[site.Span]
	if callback, ok := f.Values.Callbacks[site.Span]; ok && expr.Op == 0 {
		return v.callbackType(f, callback, read)
	}
	var input semantic.Type
	switch expr.Op {
	case semantic.ValueName:
		bs := f.Lexical.Lookup(expr.Name, site.Span)
		if len(bs) != 1 {
			return nil, nil
		}
		b := bs[0]
		if b.Kind == "import" || b.Target >= 0 && f.Declarations[b.Target].Kind == "class" {
			return v.classValue(f, expr.Name, "", site.Span)
		}
		if b.NameSite.End == 0 {
			return nil, nil
		}
		return read(semantic.ExpressionKey{Path: site.Path, Span: b.NameSite}), nil
	case semantic.AliasValue, semantic.ElementValue, semantic.MemberValue, semantic.MethodResult, semantic.AwaitValue, semantic.ContextualElement:
		inputs := read(semantic.ExpressionKey{Path: site.Path, Span: expr.Input})
		if len(inputs) == 0 && expr.Op == semantic.MemberValue {
			if base := f.Values.Values[expr.Input]; base.Op == semantic.ValueName {
				return v.classValue(f, expr.Name, base.Name, expr.Input)
			}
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
	case semantic.AliasValue:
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
		return v.methodResult(input, expr, read)
	case semantic.CallResult:
		targets, err := v.named(f, expr.Name, "", expr.Input, exportSearch{valuesOnly: true})
		if err != nil {
			return semantic.Type{}, err
		}
		return v.resultType(targets, expr.Op, read)
	case semantic.MemberValue:
		matches, err := v.lookupMembers(input, expr.Name)
		if err != nil {
			return semantic.Type{}, err
		}
		return v.resultType(v.memberBindings(matches, pkg.Reads), expr.Op, read)
	}
	return semantic.Type{}, nil
}

func (v *valueResolver) methodResult(input semantic.Type, expr semantic.ValueExpr, read semantic.ReadType) (semantic.Type, error) {
	if wrappedBy(input, semantic.ArrayLayer) {
		input.Confidence = input.Confidence.Weaker(semantic.Constrained)
		switch expr.ArrayResult {
		case semantic.AliasValue:
			return input, nil
		case semantic.ElementValue:
			return element(input), nil
		}
	}
	matches, err := v.lookupMembers(input, expr.Name)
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
	seed := owner.Values.Values[at]
	if op == semantic.CallResult || op == semantic.MethodResult || accessor(owner.Declarations[target.Declaration]) == "get" {
		seed = owner.Values.Results[at]
	}
	t, err := v.declared(owner, seed, read)
	t.Confidence = t.Confidence.Weaker(target.Confidence)
	return t, err
}
