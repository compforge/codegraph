package module

import (
	"slices"

	"github.com/compforge/codegraph/internal/analysis"
	"github.com/compforge/codegraph/pkg"
)

type valueResolver struct {
	moduleBinder
	members *analysis.TypeHierarchy
	types   *analysis.TypeFlow
}

func (v *valueResolver) named(f analysis.Facts, name, qualifier string, at analysis.Span, search exportSearch) ([]bindingTarget, error) {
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
		targets = append(targets, bindingTarget{Ref: analysis.DeclarationRef(f.Path, b.Target), Confidence: analysis.Exact})
	}
	return targets, nil
}

func (v *valueResolver) declared(f analysis.Facts, expr analysis.ValueExpr, read analysis.ReadType) (analysis.Type, error) {
	confidence := analysis.Exact
	if expr.Nullable || expr.Generic || len(expr.Filters) != 0 {
		confidence = analysis.Constrained
	}
	if expr.Op == analysis.ObjectType {
		return analysis.Type{Structural: analysis.ExpressionKey{Path: f.Path, Span: expr.Input}, Layers: expr.Layers, Filters: expr.Filters, Confidence: confidence}, nil
	}
	if expr.Op == analysis.ConstructedType {
		return v.classType(f, expr.Name, expr.Qualifier, expr.Input)
	}
	if expr.Op != analysis.NamedType {
		return analysis.Type{}, nil
	}
	if expr.Qualifier == "" && f.Lexical.TypeParameterAt(expr.Name, expr.Input) {
		return analysis.Type{}, nil
	}
	targets, err := v.named(f, expr.Name, expr.Qualifier, expr.Input, exportSearch{})
	if err != nil {
		return analysis.Type{}, err
	}
	var result analysis.Type
	for _, target := range targets {
		if !target.IsDeclaration() {
			return analysis.Type{}, nil
		}
		target.Confidence = target.Confidence.Weaker(confidence)
		d := v.files[target.Path].Declarations[target.Declaration]
		if d.Kind == "type_alias" && len(targets) == 1 {
			// Read the alias at its definition. Cyclic aliases have no seed.
			types := read(analysis.ExpressionKey{Path: target.Path, Span: d.NameSpan})
			if len(types) != 1 {
				return analysis.Type{}, nil
			}
			t := types[0]
			// Filtering the container itself says nothing about its elements.
			if len(expr.Filters) != 0 && len(t.Layers) != 0 {
				return analysis.Type{}, nil
			}
			t.Filters = slices.Concat(expr.Filters, t.Filters)
			t.Layers = slices.Concat(expr.Layers, t.Layers)
			t.Confidence = t.Confidence.Weaker(target.Confidence)
			return t, nil
		}
		if d.Kind != "interface" && d.Kind != "class" {
			return analysis.Type{}, nil
		}
		id := v.namespaces.SymbolOf(target.Ref).ID
		if result.Symbol.Anchor.IsDeclaration() && result.Symbol != id {
			return analysis.Type{}, nil
		}
		result.Symbol = id
		if expr.Generic && len(f.Values.TypeArguments[expr.Input]) != 0 {
			result.Application = analysis.ExpressionKey{Path: f.Path, Span: expr.Input}
		}
		result.Layers = expr.Layers
		result.Filters = expr.Filters
		result.Confidence = result.Confidence.Stronger(target.Confidence)
	}
	return result, nil
}

// +spec=A constructor and a static receiver require one class declaration reachable through value bindings.
// +link=component://docs/languages.md
func (v *valueResolver) classType(f analysis.Facts, name, qualifier string, at analysis.Span) (analysis.Type, error) {
	targets, err := v.named(f, name, qualifier, at, exportSearch{valuesOnly: true})
	if err != nil || len(targets) != 1 || !targets[0].IsDeclaration() {
		return analysis.Type{}, err
	}
	target := targets[0]
	if v.files[target.Path].Declarations[target.Declaration].Kind != "class" {
		return analysis.Type{}, nil
	}
	return analysis.Type{Symbol: v.namespaces.SymbolOf(target.Ref).ID, Confidence: target.Confidence.Weaker(analysis.Constrained)}, nil
}

func (v *valueResolver) classValue(f analysis.Facts, name, qualifier string, at analysis.Span) (analysis.TypeSet, error) {
	t, err := v.classType(f, name, qualifier, at)
	if err != nil || !t.Symbol.Anchor.IsDeclaration() {
		return nil, err
	}
	t.Layers = []analysis.TypeLayer{analysis.ClassValueLayer}
	return analysis.TypeSet{t}, nil
}

// Static and instance members shadow inherited names independently.
// Resolve shadowing before selecting which kinds can supply the next type.
func (v *valueResolver) lookupMembers(t analysis.Type, name string) ([]analysis.MethodTarget, error) {
	for _, filter := range t.Filters {
		if slices.Contains(filter.Names, name) != filter.Include {
			return nil, nil
		}
	}
	static := wrappedBy(t, analysis.ClassValueLayer)
	if len(t.Layers) != 0 && !static {
		return nil, nil
	}
	if path := t.Structural.Path; path != "" {
		indices := v.files[path].Values.Objects[t.Structural.Span][name]
		if len(indices) > v.limit {
			return nil, analysis.ErrEdgeLimit
		}
		var matches []analysis.MethodTarget
		for _, i := range indices {
			matches = append(matches, analysis.MethodTarget{BindingTarget: bindingTarget{Ref: analysis.DeclarationRef(path, i), Confidence: t.Confidence}})
		}
		return matches, nil
	}
	if !t.Symbol.Anchor.IsDeclaration() {
		return nil, nil
	}
	roots := []bindingTarget{{Ref: t.Symbol.Anchor, Confidence: t.Confidence}}
	return v.members.LookupMember(v.ctx, roots, name, func(r Ref) bool {
		f := v.files[r.Path]
		d := f.Declarations[r.Declaration]
		if d.Kind == "property" {
			return !static
		}
		return (d.Kind == "field" || d.Kind == "method") && f.Values != nil && f.Values.Static[d.NameSpan] == static
	}, v.limit)
}

// +spec=A known receiver rules out unrelated same-name methods, even when it has no such member.
// +link=component://docs/languages.md
func (v *valueResolver) receiverMembers(f analysis.Facts, at analysis.Span, name string) ([]analysis.MethodTarget, bool, error) {
	if f.Values == nil {
		return nil, false, nil
	}
	span, ok := f.MemberReceivers[at]
	if !ok {
		return nil, false, nil
	}
	types, err := v.types.TypeOf(v.ctx, analysis.ExpressionKey{Path: f.Path, Span: span}, v.infer)
	if err != nil || len(types) != 1 {
		return nil, false, err
	}
	matches, err := v.lookupMembers(types[0], name)
	return matches, true, err
}

// Name lookup resolves shadowing before the operation selects methods or data.
func (v *valueResolver) memberBindings(matches []analysis.MethodTarget, use pkg.RelationKind) []bindingTarget {
	var targets []bindingTarget
	for _, match := range matches {
		target := match.BindingTarget
		d := v.files[match.Path].Declarations[match.Declaration]
		kind := d.Kind
		if kind == "method" {
			switch accessor(d) {
			case "get":
				if use == pkg.Writes || use == analysis.ReadWriteUse || use == analysis.CallTargetUse {
					continue
				}
			case "set":
				if use != pkg.Writes {
					continue
				}
			default:
				if use != analysis.CallTargetUse {
					continue
				}
			}
		}
		if match.Inherited || len(matches) > 1 || kind == "field" || kind == "method" {
			target.Confidence = target.Confidence.Weaker(analysis.Constrained)
		}
		targets = append(targets, target)
	}
	return targets
}

// Both annotated call receivers and member reads ask for the type at
// the source of the expression. The shared worklist records dependencies.
func (v *valueResolver) infer(site analysis.ExpressionKey, read analysis.ReadType) (analysis.TypeSet, error) {
	f := v.files[site.Path]
	if f.Values == nil {
		return nil, nil
	}
	expr := f.Values.Values[site.Span]
	if callback, ok := f.Values.Callbacks[site.Span]; ok && expr.Op == 0 {
		return v.callbackType(f, callback, read)
	}
	var input analysis.Type
	switch expr.Op {
	case analysis.ValueName:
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
		return read(analysis.ExpressionKey{Path: site.Path, Span: b.NameSite}), nil
	case analysis.AliasValue, analysis.ElementValue, analysis.MemberValue, analysis.MethodResult, analysis.AwaitValue, analysis.ContextualElement:
		inputs := read(analysis.ExpressionKey{Path: site.Path, Span: expr.Input})
		if len(inputs) == 0 && expr.Op == analysis.MemberValue {
			if base := f.Values.Values[expr.Input]; base.Op == analysis.ValueName {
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

func (v *valueResolver) apply(f analysis.Facts, expr analysis.ValueExpr, input analysis.Type, read analysis.ReadType) (analysis.Type, error) {
	switch expr.Op {
	case analysis.NamedType, analysis.ObjectType, analysis.ConstructedType:
		return v.declared(f, expr, read)
	case analysis.AliasValue:
		return input, nil
	case analysis.ElementValue, analysis.ContextualElement:
		t := element(input)
		if expr.Op == analysis.ContextualElement {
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
		return v.methodResult(input, expr, read)
	case analysis.CallResult:
		targets, err := v.named(f, expr.Name, "", expr.Input, exportSearch{valuesOnly: true})
		if err != nil {
			return analysis.Type{}, err
		}
		return v.resultType(targets, expr.Op, read)
	case analysis.MemberValue:
		matches, err := v.lookupMembers(input, expr.Name)
		if err != nil {
			return analysis.Type{}, err
		}
		return v.resultType(v.memberBindings(matches, pkg.Reads), expr.Op, read)
	}
	return analysis.Type{}, nil
}

func (v *valueResolver) methodResult(input analysis.Type, expr analysis.ValueExpr, read analysis.ReadType) (analysis.Type, error) {
	if wrappedBy(input, analysis.ArrayLayer) {
		input.Confidence = input.Confidence.Weaker(analysis.Constrained)
		switch expr.ArrayResult {
		case analysis.AliasValue:
			return input, nil
		case analysis.ElementValue:
			return element(input), nil
		}
	}
	matches, err := v.lookupMembers(input, expr.Name)
	if err != nil || len(matches) != 1 {
		return analysis.Type{}, err
	}
	target := matches[0].BindingTarget
	if d := v.files[target.Path].Declarations[target.Declaration]; d.Kind != "method" || accessor(d) != "" {
		return analysis.Type{}, nil
	}
	// An annotated method describes the return contract, not runtime dispatch.
	target.Confidence = target.Confidence.Weaker(analysis.Constrained)
	return v.resultType([]bindingTarget{target}, expr.Op, read)
}

func (v *valueResolver) resultType(targets []bindingTarget, op analysis.ValueOp, read analysis.ReadType) (analysis.Type, error) {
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
	if op == analysis.CallResult || op == analysis.MethodResult || accessor(owner.Declarations[target.Declaration]) == "get" {
		seed = owner.Values.Results[at]
	}
	t, err := v.declared(owner, seed, read)
	t.Confidence = t.Confidence.Weaker(target.Confidence)
	return t, err
}

// +spec=Contextual callback types require a unique interface member. Resolve type arguments at the application site and concrete parameter types at the declaration site.
// +link=component://docs/languages.md
func (v *valueResolver) callbackType(f analysis.Facts, hint analysis.CallbackParameter, read analysis.ReadType) (analysis.TypeSet, error) {
	contract := hint.Contract
	confidence := analysis.Constrained
	if hint.Callee.Op != 0 {
		targets, err := v.named(f, hint.Callee.Name, "", hint.Callee.Input, exportSearch{valuesOnly: true})
		if err != nil || len(targets) != 1 || !targets[0].IsDeclaration() {
			return nil, err
		}
		target := targets[0]
		f = v.files[target.Path]
		decl := f.Declarations[target.Declaration]
		if f.Values == nil || decl.Kind != "function" && !decl.Callable {
			return nil, nil
		}
		params := f.Values.Parameters[decl.NameSpan]
		if hint.Argument >= len(params) {
			return nil, nil
		}
		contract = params[hint.Argument]
		confidence = confidence.Weaker(target.Confidence)
	}
	if contract.Op != analysis.NamedType {
		return nil, nil
	}
	owner, err := v.declared(f, contract, read)
	if err != nil || !owner.Symbol.Anchor.IsDeclaration() || len(owner.Layers) != 0 {
		return nil, err
	}
	matches, err := v.lookupMembers(owner, hint.Member)
	if err != nil || len(matches) != 1 || matches[0].Inherited {
		return nil, err
	}
	m := matches[0]
	source := v.files[m.Path]
	decl := source.Declarations[m.Declaration]
	if decl.Parent < 0 || source.Values == nil {
		return nil, nil
	}
	parent := source.Declarations[decl.Parent]
	params := source.Values.Parameters[decl.NameSpan]
	if parent.Kind != "interface" || hint.Position >= len(params) {
		return nil, nil
	}
	typ := params[hint.Position]
	if typ.Generic {
		return nil, nil
	}
	if typ.Op == analysis.NamedType && typ.Qualifier == "" {
		if i := slices.Index(source.Values.TypeParameters[parent.NameSpan], typ.Name); i >= 0 {
			site := owner.Application
			if site.Path == "" || len(typ.Layers) != 0 || len(typ.Filters) != 0 {
				return nil, nil
			}
			source = v.files[site.Path]
			args := source.Values.TypeArguments[site.Span]
			if i >= len(args) {
				return nil, nil
			}
			typ = args[i]
		}
	}
	t, err := v.declared(source, typ, read)
	if err != nil || !t.Symbol.Anchor.IsDeclaration() && t.Structural.Path == "" {
		return nil, err
	}
	t.Confidence = t.Confidence.Weaker(confidence).Weaker(m.Confidence)
	return analysis.TypeSet{t}, nil
}

func accessor(d analysis.Declaration) string {
	if d.Method != nil {
		for _, m := range d.Method.Modifiers {
			if m.NodeType == "get" || m.NodeType == "set" {
				return m.NodeType
			}
		}
	}
	return ""
}
