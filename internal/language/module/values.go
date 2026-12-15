package module

import "github.com/compforge/codegraph/internal/analysis"

// Type identity is a set of contributing declarations, never a spelling.
// Arrays track the number of element operations required before member lookup.
type valueType struct {
	declarations []bindingTarget
	arrays       int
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
	return valueType{targets, expr.Arrays}, nil
}

func (v *valueResolver) fields(t valueType, name string) ([]bindingTarget, error) {
	if t.arrays != 0 || len(t.declarations) == 0 {
		return nil, nil
	}
	matches, err := v.members.LookupMember(v.ctx, t.declarations, name, func(r Ref) bool {
		f := v.files[r.Path]
		d := f.Declarations[r.Declaration]
		return d.Kind == "property" || d.Kind == "field" && f.Values != nil && !f.Values.Static[d.NameSpan]
	}, v.limit)
	if err != nil {
		return nil, err
	}
	var targets []bindingTarget
	for _, match := range matches {
		target := match.BindingTarget
		if match.Inherited || len(matches) > 1 || v.files[match.Path].Declarations[match.Declaration].Kind == "field" {
			target.Confidence = target.Confidence.Weaker(analysis.Scoped)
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
		case analysis.AliasValue, analysis.ElementValue, analysis.MemberValue:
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
		var err error
		switch expr.Op {
		case analysis.NamedType:
			t, err = v.declared(f, expr)
		case analysis.ElementValue:
			if t.arrays > 0 {
				t.arrays--
			} else {
				t = valueType{}
			}
		case analysis.CallResult, analysis.MemberValue:
			var targets []bindingTarget
			if expr.Op == analysis.CallResult {
				targets, err = v.named(f, expr.Name, "", expr.Input)
			} else {
				targets, err = v.fields(t, expr.Name)
			}
			if err == nil {
				t, err = v.resultType(targets, expr.Op)
			}
		}
		if err != nil {
			return valueType{}, err
		}
		v.known[key] = t
	}
	return t, nil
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
	if op == analysis.CallResult {
		seed = owner.Values.Results[at]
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
