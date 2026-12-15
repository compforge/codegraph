package module

import "github.com/compforge/codegraph/internal/analysis"

// Type identity is a set of contributing declarations, never a spelling.
// Outer layers must be consumed before member lookup. A constrained
// step caps all subsequent proofs without weakening a cached receiver.
type valueType struct {
	declarations []bindingTarget
	layers       []analysis.TypeLayer
	constrained  bool
}
type valueSite struct {
	path string
	span analysis.Span
}

type valueResolver struct {
	moduleBinder
	members *analysis.MethodIndex
	known   map[valueSite]valueType
}

func (v *valueResolver) named(f analysis.Facts, name, qualifier string, at analysis.Span) ([]bindingTarget, error) {
	local := name
	if qualifier != "" {
		local = qualifier
	}
	bs := f.Lexical.Lookup(local, at)
	if len(bs) == 1 && bs[0].Kind == "import" {
		targets, _, err := v.useTargets(f, name, qualifier, at)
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

func (v *valueResolver) declared(f analysis.Facts, expr analysis.ValueExpr) (valueType, error) {
	if expr.Qualifier == "" && f.Lexical.TypeParameterAt(expr.Name, expr.Input) {
		return valueType{}, nil
	}
	targets, err := v.named(f, expr.Name, expr.Qualifier, expr.Input)
	if err != nil {
		return valueType{}, err
	}
	for _, t := range targets {
		if !t.IsDeclaration() {
			return valueType{}, nil
		}
		d := v.files[t.Path].Declarations[t.Declaration]
		flow := v.files[t.Path].Values
		if d.Kind != "interface" && d.Kind != "class" && (d.Kind != "type_alias" || flow == nil || !flow.ObjectAliases[d.NameSpan]) {
			return valueType{}, nil
		}
		// Only same-scope interface declarations may contribute to one type.
		if len(targets) > 1 && (d.Kind != "interface" || t.Path != targets[0].Path || d.Parent != v.files[t.Path].Declarations[targets[0].Declaration].Parent) {
			return valueType{}, nil
		}
	}
	return valueType{declarations: targets, layers: expr.Layers}, nil
}

// An instance property can override an inherited method and vice versa.
// Resolve shadowing before selecting which kinds can supply the next type.
func (v *valueResolver) instanceMembers(t valueType, name string) ([]analysis.MethodTarget, error) {
	if len(t.layers) != 0 || len(t.declarations) == 0 {
		return nil, nil
	}
	return v.members.LookupMember(v.ctx, t.declarations, name, func(r Ref) bool {
		f := v.files[r.Path]
		d := f.Declarations[r.Declaration]
		return d.Kind == "property" || (d.Kind == "field" || d.Kind == "method") && f.Values != nil && !f.Values.Static[d.NameSpan]
	}, v.limit)
}

func (v *valueResolver) fields(t valueType, name string) ([]bindingTarget, error) {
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
		if t.constrained || match.Inherited || len(matches) > 1 || kind == "field" {
			target.Confidence = target.Confidence.Weaker(analysis.Constrained)
		}
		targets = append(targets, target)
	}
	return targets, nil
}

// Each step depends on at most one expression. Walk back to a type seed,
// then apply selectors in source order. A cycle has no independent seed.
// +spec=Inference is memoized per build, including unknown types. Cached syntax never stores resolved targets.
// +link=component://docs/build.md
func (v *valueResolver) resolve(site valueSite) (valueType, error) {
	var pending []valueSite
	t, ok := v.known[site]
	for !ok {
		if err := v.ctx.Err(); err != nil {
			return valueType{}, err
		}
		f := v.files[site.path]
		if f.Values == nil {
			break
		}
		expr := f.Values.Values[site.span]
		v.known[site] = valueType{}
		pending = append(pending, site)
		switch expr.Op {
		case analysis.ValueName:
			bs := f.Lexical.Lookup(expr.Name, site.span)
			if len(bs) != 1 || bs[0].NameSite.End == 0 {
				ok = true
				break
			}
			site.span = bs[0].NameSite
		case analysis.AliasValue, analysis.ElementValue, analysis.MemberValue, analysis.MethodResult, analysis.AwaitValue, analysis.CallbackElement:
			site.span = expr.Input
		default:
			ok = true
		}
		if !ok {
			t, ok = v.known[site]
		}
	}
	for i := len(pending) - 1; i >= 0; i-- {
		key := pending[i]
		f := v.files[key.path]
		expr := f.Values.Values[key.span]
		if err := v.ctx.Err(); err != nil {
			return valueType{}, err
		}
		next, err := v.apply(f, expr, t)
		if err != nil {
			return valueType{}, err
		}
		t = next
		v.known[key] = t
	}
	return t, nil
}

func (t valueType) wrappedBy(layer analysis.TypeLayer) bool {
	return len(t.layers) > 0 && t.layers[0] == layer
}

func (t valueType) element() valueType {
	if !t.wrappedBy(analysis.ArrayLayer) {
		return valueType{}
	}
	t.layers = t.layers[1:]
	return t
}

func (v *valueResolver) apply(f analysis.Facts, expr analysis.ValueExpr, input valueType) (valueType, error) {
	switch expr.Op {
	case analysis.NamedType:
		return v.declared(f, expr)
	case analysis.ValueName, analysis.AliasValue:
		return input, nil
	case analysis.ElementValue, analysis.CallbackElement:
		t := input.element()
		if expr.Op == analysis.CallbackElement {
			t.constrained = true
		}
		return t, nil
	case analysis.AwaitValue:
		if !input.wrappedBy(analysis.PromiseLayer) {
			return valueType{}, nil
		}
		for input.wrappedBy(analysis.PromiseLayer) {
			input.layers = input.layers[1:]
		}
		return input, nil
	case analysis.MethodResult:
		return v.methodResult(input, expr)
	case analysis.CallResult:
		targets, err := v.named(f, expr.Name, "", expr.Input)
		if err != nil {
			return valueType{}, err
		}
		return v.resultType(targets, expr.Op)
	case analysis.MemberValue:
		targets, err := v.fields(input, expr.Name)
		if err != nil {
			return valueType{}, err
		}
		return v.resultType(targets, expr.Op)
	}
	return valueType{}, nil
}

func (v *valueResolver) methodResult(input valueType, expr analysis.ValueExpr) (valueType, error) {
	if input.wrappedBy(analysis.ArrayLayer) {
		input.constrained = true
		switch expr.ArrayResult {
		case analysis.AliasValue:
			return input, nil
		case analysis.ElementValue:
			return input.element(), nil
		}
	}
	matches, err := v.instanceMembers(input, expr.Name)
	if err != nil || len(matches) != 1 {
		return valueType{}, err
	}
	target := matches[0].BindingTarget
	if v.files[target.Path].Declarations[target.Declaration].Kind != "method" {
		return valueType{}, nil
	}
	// An annotated method describes the return contract, not runtime dispatch.
	target.Confidence = target.Confidence.Weaker(analysis.Constrained)
	return v.resultType([]bindingTarget{target}, expr.Op)
}

func (v *valueResolver) resultType(targets []bindingTarget, op analysis.ValueOp) (valueType, error) {
	if len(targets) != 1 || !targets[0].IsDeclaration() {
		return valueType{}, nil
	}
	target := targets[0]
	owner := v.files[target.Path]
	if owner.Values == nil {
		return valueType{}, nil
	}
	at := owner.Declarations[target.Declaration].NameSpan
	seed := owner.Values.Values[at]
	if op == analysis.CallResult || op == analysis.MethodResult {
		seed = owner.Values.Results[at]
	}
	// A property with an inline object type contributes the namespace
	// of its nested members. Do not flatten arbitrary function bodies.
	if op == analysis.MemberValue && seed.Op == analysis.ObjectType {
		return valueType{declarations: targets, layers: seed.Layers}, nil
	}
	if seed.Op != analysis.NamedType {
		return valueType{}, nil
	}
	t, err := v.declared(owner, seed)
	for j := range t.declarations {
		t.declarations[j].Confidence = t.declarations[j].Confidence.Weaker(target.Confidence)
	}
	return t, err
}
