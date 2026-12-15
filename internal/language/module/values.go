package module

import "github.com/compforge/codegraph/internal/analysis"

type valueResolver struct {
	moduleBinder
	members *analysis.MethodIndex
	types   *analysis.TypeFlow
}

func (v *valueResolver) named(f analysis.Facts, name, qualifier string, at analysis.Span) ([]bindingTarget, error) {
	local := name
	if qualifier != "" {
		local = qualifier
	}
	bs := f.Lexical.Lookup(local, at)
	if len(bs) == 1 && bs[0].Kind == "import" {
		targets, _, err := v.useImportTargets(f, name, qualifier, at, bs[0].Span)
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
		targets = append(targets, bindingTarget{Ref: analysis.DeclarationRef(f.Path, b.Target), Confidence: analysis.Exact})
	}
	return targets, nil
}

func (v *valueResolver) declared(f analysis.Facts, expr analysis.ValueExpr) (analysis.Type, error) {
	if expr.Qualifier == "" && f.Lexical.TypeParameterAt(expr.Name, expr.Input) {
		return analysis.Type{}, nil
	}
	targets, err := v.named(f, expr.Name, expr.Qualifier, expr.Input)
	if err != nil {
		return analysis.Type{}, err
	}
	var result analysis.Type
	for _, target := range targets {
		if !target.IsDeclaration() {
			return analysis.Type{}, nil
		}
		d := v.files[target.Path].Declarations[target.Declaration]
		flow := v.files[target.Path].Values
		if d.Kind != "interface" && d.Kind != "class" && (d.Kind != "type_alias" || flow == nil || !flow.ObjectAliases[d.NameSpan]) {
			return analysis.Type{}, nil
		}
		id := v.namespaces.SymbolOf(target.Ref).ID
		if result.Symbol.Anchor.IsDeclaration() && result.Symbol != id {
			return analysis.Type{}, nil
		}
		result.Symbol = id
		result.Layers = expr.Layers
		result.Confidence = result.Confidence.Stronger(target.Confidence)
	}
	return result, nil
}

// An instance property can override an inherited method and vice versa.
// Resolve shadowing before selecting which kinds can supply the next type.
func (v *valueResolver) instanceMembers(t analysis.Type, name string) ([]analysis.MethodTarget, error) {
	if len(t.Layers) != 0 || !t.Symbol.Anchor.IsDeclaration() {
		return nil, nil
	}
	roots := []bindingTarget{{Ref: t.Symbol.Anchor, Confidence: t.Confidence}}
	return v.members.LookupMember(v.ctx, roots, name, func(r Ref) bool {
		f := v.files[r.Path]
		d := f.Declarations[r.Declaration]
		return d.Kind == "property" || (d.Kind == "field" || d.Kind == "method") && f.Values != nil && !f.Values.Static[d.NameSpan]
	}, v.limit)
}

func (v *valueResolver) fields(t analysis.Type, name string) ([]bindingTarget, error) {
	matches, err := v.instanceMembers(t, name)
	if err != nil {
		return nil, err
	}
	var targets []bindingTarget
	for _, match := range matches {
		target := match.BindingTarget
		kind := v.files[match.Path].Declarations[match.Declaration].Kind
		if kind == "method" {
			continue
		}
		if match.Inherited || len(matches) > 1 || kind == "field" {
			target.Confidence = target.Confidence.Weaker(analysis.Constrained)
		}
		targets = append(targets, target)
	}
	return targets, nil
}

// Both annotated call receivers and member reads ask for the type at
// the source of the expression. The shared worklist records dependencies.
func (v *valueResolver) infer(site analysis.ExpressionKey, read analysis.ReadType) (analysis.TypeSet, error) {
	f := v.files[site.Path]
	if f.Values == nil {
		return nil, nil
	}
	expr := f.Values.Values[site.Span]
	var input analysis.Type
	switch expr.Op {
	case analysis.ValueName:
		bs := f.Lexical.Lookup(expr.Name, site.Span)
		if len(bs) != 1 || bs[0].NameSite.End == 0 {
			return nil, nil
		}
		return read(analysis.ExpressionKey{Path: site.Path, Span: bs[0].NameSite}), nil
	case analysis.AliasValue, analysis.ElementValue, analysis.MemberValue, analysis.MethodResult, analysis.AwaitValue, analysis.CallbackElement:
		inputs := read(analysis.ExpressionKey{Path: site.Path, Span: expr.Input})
		if len(inputs) != 1 {
			return nil, nil
		}
		input = inputs[0]
	}
	t, err := v.apply(f, expr, input)
	if err != nil || !t.Symbol.Anchor.IsDeclaration() {
		return nil, err
	}
	return analysis.TypeSet{t}, nil
}

func wrappedBy(t analysis.Type, layer analysis.TypeLayer) bool {
	return len(t.Layers) > 0 && t.Layers[0] == layer
}

func element(t analysis.Type) analysis.Type {
	if !wrappedBy(t, analysis.ArrayLayer) {
		return analysis.Type{}
	}
	t.Layers = t.Layers[1:]
	return t
}

func (v *valueResolver) apply(f analysis.Facts, expr analysis.ValueExpr, input analysis.Type) (analysis.Type, error) {
	switch expr.Op {
	case analysis.NamedType:
		return v.declared(f, expr)
	case analysis.AliasValue:
		return input, nil
	case analysis.ElementValue, analysis.CallbackElement:
		t := element(input)
		if expr.Op == analysis.CallbackElement {
			t.Confidence = t.Confidence.Weaker(analysis.Constrained)
		}
		return t, nil
	case analysis.AwaitValue:
		if !wrappedBy(input, analysis.PromiseLayer) {
			return analysis.Type{}, nil
		}
		for wrappedBy(input, analysis.PromiseLayer) {
			input.Layers = input.Layers[1:]
		}
		return input, nil
	case analysis.MethodResult:
		return v.methodResult(input, expr)
	case analysis.CallResult:
		targets, err := v.named(f, expr.Name, "", expr.Input)
		if err != nil {
			return analysis.Type{}, err
		}
		return v.resultType(targets, expr.Op)
	case analysis.MemberValue:
		targets, err := v.fields(input, expr.Name)
		if err != nil {
			return analysis.Type{}, err
		}
		return v.resultType(targets, expr.Op)
	}
	return analysis.Type{}, nil
}

func (v *valueResolver) methodResult(input analysis.Type, expr analysis.ValueExpr) (analysis.Type, error) {
	if wrappedBy(input, analysis.ArrayLayer) {
		input.Confidence = input.Confidence.Weaker(analysis.Constrained)
		switch expr.ArrayResult {
		case analysis.AliasValue:
			return input, nil
		case analysis.ElementValue:
			return element(input), nil
		}
	}
	matches, err := v.instanceMembers(input, expr.Name)
	if err != nil || len(matches) != 1 {
		return analysis.Type{}, err
	}
	target := matches[0].BindingTarget
	if v.files[target.Path].Declarations[target.Declaration].Kind != "method" {
		return analysis.Type{}, nil
	}
	// An annotated method describes the return contract, not runtime dispatch.
	target.Confidence = target.Confidence.Weaker(analysis.Constrained)
	return v.resultType([]bindingTarget{target}, expr.Op)
}

func (v *valueResolver) resultType(targets []bindingTarget, op analysis.ValueOp) (analysis.Type, error) {
	if len(targets) != 1 || !targets[0].IsDeclaration() {
		return analysis.Type{}, nil
	}
	target := targets[0]
	owner := v.files[target.Path]
	if owner.Values == nil {
		return analysis.Type{}, nil
	}
	at := owner.Declarations[target.Declaration].NameSpan
	seed := owner.Values.Values[at]
	if op == analysis.CallResult || op == analysis.MethodResult {
		seed = owner.Values.Results[at]
	}
	// A property with an inline object type contributes the namespace
	// of its nested members. Do not flatten arbitrary function bodies.
	if op == analysis.MemberValue && seed.Op == analysis.ObjectType {
		return analysis.Type{Symbol: v.namespaces.SymbolOf(target.Ref).ID, Confidence: target.Confidence, Layers: seed.Layers}, nil
	}
	if seed.Op != analysis.NamedType {
		return analysis.Type{}, nil
	}
	t, err := v.declared(owner, seed)
	t.Confidence = t.Confidence.Weaker(target.Confidence)
	return t, err
}
