package module

import (
	"context"
	"strconv"

	"github.com/compforge/codegraph/internal/analysis/flow"
	"github.com/compforge/codegraph/internal/analysis/inference"
	"github.com/compforge/codegraph/internal/analysis/types"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

func (r Rules) values(ctx context.Context, g *ir.Graph, limit int) *valueResolver {
	return &valueResolver{moduleBinder: moduleBinder{ctx, g.Scope.Files, limit, &NamespaceIndex{g.Index, r.Policy}}, graph: g, library: r.Library}
}

func (v *valueResolver) inference() inference.Analysis {
	return inference.Analysis{
		Values: &v.graph.Values, Selections: v.graph.Selections,
		Expression: v.infer, OuterType: v.outerArray,
		Member: v.selectProperty, Widen: v.widenProperty, Apparent: v.apparentReceiver, AtRead: v.atMemberRead,
	}
}

func (r Rules) GuardOperands(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	resolver := r.values(ctx, g, limit)
	solver := resolver.inference()
	for _, path := range paths {
		var tags map[ir.Span]*ir.Literal
		for site := range g.Flow[path].Operands {
			if err := solver.Solve(ctx, ir.ExpressionKey{Path: path, Span: site}); err != nil {
				return err
			}
		}
		// Bind before joining paths. Two different spellings or source sites
		// may test the same class, while a shadowed name may not.
		for _, block := range g.Flow[path].Blocks {
			for i, edge := range block.Successors {
				guard := edge.Guard
				if guard == nil {
					continue
				}
				if guard.AfterCall != nil || guard.Kind == ir.TypeTest {
					ok, err := resolver.bindPredicate(g.Scope.Files[path], guard)
					if err != nil {
						return err
					}
					if !ok {
						block.Successors[i].Guard = nil
						continue
					}
				}
				if guard.Operand.End == 0 {
					continue
				}
				if guard.Kind == ir.LiteralMatch {
					if tags == nil {
						tags = make(map[ir.Span]*ir.Literal)
					}
					if _, known := tags[guard.Operand]; !known {
						if err := resolver.bindTags(g.Scope.Files[path], guard, tags); err != nil {
							return err
						}
					}
					lit := tags[guard.Operand]
					if lit == nil {
						block.Successors[i].Guard = nil
					} else {
						guard.Values = ir.LiteralSet{*lit: {}}
					}
					continue
				}
				if guard.Kind != ir.InstanceOf {
					continue
				}
				values := g.Values.Read(ir.ExpressionKey{Path: path, Span: guard.Operand})
				if len(values) == 1 && len(values[0].Layers) == 1 && wrappedBy(values[0], ir.ClassValueLayer) {
					guard.Target = &values[0]
				}
			}
		}
	}
	return ctx.Err()
}

// +spec=Only selected uses and annotations seed joint inference. A selector
// and its enclosing expression share the same receiver proof at the use.
// +link=component://docs/pass.md#成员读取的推导需求
func (r Rules) Inference(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	if err := inference.PlanMemberReads(ctx, g, paths); err != nil {
		return err
	}
	resolver := r.values(ctx, g, limit)
	solver := resolver.inference()
	for _, path := range paths {
		f := g.Scope.Files[path]
		if f.Values == nil && len(g.Narrowed[path]) == 0 {
			continue
		}
		var roots []inference.MemberKey
		demand := func(token ir.Span, name string) {
			span, ok := f.MemberReceivers[token]
			if !ok {
				return
			}
			if _, narrowed := g.Narrowed[path][span]; !narrowed && !f.Values.HasOperand(span) {
				return
			}
			roots = append(roots, resolver.memberKey(f, ir.ValueExpr{Input: span, Selector: token, Name: name}))
		}
		for _, i := range g.MemberUses[path] {
			ref := f.References[i]
			demand(ref.Span, ref.Name)
		}
		for call := range f.CandidateCalls {
			demand(call.CalleeSpan(), call.Name)
			// A discarded result still needs a target. The copied member
			// can be in a different document or a destructuring pattern.
			for _, at := range g.Callables[ir.SourceLocation{Path: path, Span: call.CalleeSpan()}].Operands {
				owner := g.Scope.Files[at.Path]
				roots = append(roots, resolver.memberKey(owner, owner.Values.Values[at.Span]))
			}
			for _, hint := range call.Targets {
				if hint.Annotation.End > hint.Annotation.Start {
					if err := solver.Solve(ctx, ir.ExpressionKey{Path: path, Span: hint.Annotation}); err != nil {
						return err
					}
				}
			}
		}
		if err := solver.SolveMembers(ctx, roots); err != nil {
			return err
		}
	}
	return ctx.Err()
}

type valueResolver struct {
	// The reaching operands are fixed per load, even while their types converge.
	arrayLoads          map[ir.ExpressionKey][]ir.ArrayElement
	activeBases         map[ir.Ref]bool
	inheritedProperties map[ir.Ref]map[string]bool
	written             annotationCache
	library             ir.Library
	moduleBinder
	graph *ir.Graph
}

// Both annotated call receivers and member reads ask for the type at
// the source of the expression. The shared worklist records dependencies.
func (v *valueResolver) infer(site ir.ExpressionKey, read inference.ReadType, member inference.ReadMember) (ir.TypeSet, error) {
	switch site.Role {
	case ir.ArrayReceiver:
		return v.arrayReceiver(site, read, member)
	case ir.ReceiverType:
		return v.receiverType(site, read)
	case ir.TypeBound:
		return v.typeBound(site, read)
	case ir.TypeDefault:
		template, err := v.declared(v.files[site.Path], v.files[site.Path].Values.TypeDefaults[site.Span][site.Slot].Template, read)
		if err != nil || !template.Known() {
			return nil, err
		}
		return ir.TypeSet{template}, nil
	case ir.TypeArgument:
		return v.typeArgument(site, read, member)
	case ir.DeclarationType:
		// Flow guards refine a load, never the shared declaration.
		return v.inferValue(site, read, member)
	case ir.ExpectedType:
		f := v.files[site.Path]
		return v.expectedType(f, f.Values.Contexts[site.Span], read, member)
	case ir.FunctionResult:
		f := v.files[site.Path]
		if f.Values != nil {
			if ann, written := f.Values.Results[site.Span]; written {
				t, err := v.declared(f, ann, read)
				if err != nil || !t.Known() {
					return nil, err
				}
				return ir.TypeSet{t}, nil
			}
		}
		fn := v.graph.Flow[site.Path].Functions[site.Span]
		if fn.DeclaredResult {
			return nil, nil
		}
		mode := literalJoin
		if fn.Async {
			mode = asyncJoin
		}
		return v.joinValueTypes(site.Path, fn.Returns, mode, read)
	}
	if t := v.graph.Narrowed[site.Path][site.Span]; t.Known() {
		// A predicate may itself assert a discriminated union.
		if t.Compound != nil {
			narrowed, err := v.narrow(site, t)
			if err != nil || !narrowed.Known() {
				return nil, err
			}
			t = narrowed
		}
		return ir.TypeSet{t}, nil
	}
	candidates, err := v.inferValue(site, read, member)
	if err != nil || len(candidates) != 1 {
		return candidates, err
	}
	t := candidates[0]
	if t.Expression != nil || t.Compound != nil {
		t, err = v.evaluate(t, read)
		if err != nil || !t.Known() {
			return nil, err
		}
		candidates = ir.TypeSet{t}
	}
	// Apply facts at the load before consuming the value as a guarded
	// receiver. A branch known to be undefined cannot dispatch an optional call.
	if len(v.graph.Conditions[site.Path]) != 0 {
		t, err = v.narrow(site, t)
		if err != nil || !t.Known() {
			return nil, err
		}
		candidates = ir.TypeSet{t}
	}
	if flow := v.files[site.Path].Values; flow != nil && flow.NonNull[site.Span] {
		t, err = v.projection(read).NonNullable(t)
		if err != nil || !t.Known() {
			return nil, err
		}
		candidates = ir.TypeSet{t}
	}
	return candidates, nil
}

func (v *valueResolver) inferValue(site ir.ExpressionKey, read inference.ReadType, member inference.ReadMember) (ir.TypeSet, error) {
	f := v.files[site.Path]
	expr, guard := v.graph.Flow[site.Path].Operands[site.Span]
	if site.Role == ir.DeclarationType || !guard {
		if f.Values == nil {
			return nil, nil
		}
		expr = f.Values.Values[site.Span]
		if site.Role == ir.DeclarationType && expr.InitializerOnly {
			return nil, nil
		}
		if f.Values.Contexts[site.Span].Kind == ir.ParameterContext && expr.Op == 0 {
			return read(ir.ExpectedTypeKey(site.Path, site.Span)), nil
		}
	}
	if expr.Op == ir.ReceiverValue {
		return read(ir.ExpressionKey{Path: site.Path, Span: expr.Input, Role: ir.ReceiverType}), nil
	}
	if expr.Op == ir.MethodResult || expr.Op == ir.CallResult {
		t, err := v.callResult(f, expr, read, member)
		if err != nil || !t.Known() {
			return nil, err
		}
		return ir.TypeSet{t}, nil
	}
	if expr.Op == ir.ValueName || expr.Op == ir.MemberValue {
		at := ir.SourceLocation{Path: f.Path, Span: site.Span}
		if b, ok := v.graph.Names[at]; ok {
			// A written or contextual type owns the declaration. An untyped
			// local instead depends on the values reaching this particular read.
			if expr.Op == ir.ValueName && b.ValueSite.Path == f.Path {
				declared := f.Values.HasOperand(b.ValueSite.Span)
				if !declared || f.Values.Values[b.ValueSite.Span].Op == ir.AliasValue {
					if t, tracked, err := v.arrayAtLoad(site, read); tracked || err != nil {
						return t, err
					}
				}
				if !declared {
					if sources := v.graph.ValueSources(at); len(sources) > 0 {
						return v.joinValueTypes(f.Path, sources, flowJoin, read)
					}
				}
			}
			if expr.Op == ir.ValueName && len(b.Targets) == 0 && b.ValueSite.End == 0 {
				binding := externalDeclaration(f, expr.Name, expr.Qualifier, site.Span, valueDeclarations)
				if t := v.library.DeclarationType(binding.Value); t.Known() {
					return ir.TypeSet{t}, nil
				}
			}
			return v.bindingType(b, read), nil
		}
	}
	var input ir.Type
	switch expr.Op {
	case ir.InstanceType:
		classes := read(ir.ExpressionKey{Path: site.Path, Span: expr.Input})
		if len(classes) != 1 || !wrappedBy(classes[0], ir.ClassValueLayer) {
			return nil, nil
		}
		instance := classes[0]
		instance.Layers = expr.Layers
		instance.MemberRules = expr.MemberRules
		instance.Confidence = instance.Confidence.Weaker(ir.Constrained)
		return ir.TypeSet{instance}, nil
	case ir.ObjectValue:
		return ir.TypeSet{{Structural: ir.ExpressionKey{Path: site.Path, Span: expr.Input}, Confidence: ir.Constrained}}, nil
	case ir.ErasedValue:
		inputs := read(ir.ExpressionKey{Path: site.Path, Span: expr.Input})
		if len(inputs) == 1 && v.library.IsDynamic(inputs[0]) {
			return inputs, nil
		}
		return nil, nil
	case ir.AssertedValue:
		t, err := v.readType(ir.ExpressionKey{Path: f.Path, Span: expr.Application, Role: ir.TypeArgument}, read)
		if err != nil || !t.Known() {
			return nil, err
		}
		t.Confidence = t.Confidence.Weaker(ir.Constrained)
		return ir.TypeSet{t}, nil
	case ir.NumericUpdate:
		return v.numericUpdate(site, expr, read)
	case ir.AddValue, ir.ArithmeticValue:
		left := read(ir.ExpressionKey{Path: site.Path, Span: expr.Input})
		right := read(ir.ExpressionKey{Path: site.Path, Span: expr.Alternative})
		return arithmetic(expr.Op, left, right), nil
	case ir.ArrayValue:
		return v.arrayValue(site.Path, f.Values.Elements[site.Span], read)
	case ir.ChoiceValue:
		return v.joinValueTypes(site.Path, []ir.Span{expr.Input, expr.Alternative}, choiceJoin, read)
	case ir.AliasValue, ir.DefaultValue, ir.ElementValue, ir.MemberValue, ir.AwaitValue, ir.IterationValue, ir.BindingElement, ir.BindingSuffix, ir.IndexedValue:
		key := ir.ExpressionKey{Path: site.Path, Span: expr.Input}
		if expr.Op == ir.MemberValue {
			key = v.memberKey(f, expr).Receiver
		}
		inputs := read(key)
		if len(inputs) != 1 {
			return nil, nil
		}
		input = inputs[0]
	}
	t, err := v.apply(f, expr, input, read, member)
	if err != nil || !t.Known() {
		return nil, err
	}
	return ir.TypeSet{t}, nil
}

// +spec=Concatenation needs a single proven string. Addition needs
// two numbers. Other arithmetic with a number cannot return bigint.
// +link=component://docs/analysis.md#表达式类型
func arithmetic(op ir.ValueOp, left, right ir.TypeSet) ir.TypeSet {
	a, b := scalar(left), scalar(right)
	kind := ir.Number
	if op == ir.AddValue {
		if a.Intrinsic == ir.Number && b.Intrinsic == ir.Number {
			return ir.TypeSet{{Intrinsic: ir.Number, Confidence: a.Confidence.Weaker(b.Confidence).Weaker(ir.Constrained)}}
		}
		kind = ir.String
	}
	var proof ir.Confidence
	if a.Intrinsic == kind {
		proof = a.Confidence
	}
	if b.Intrinsic == kind {
		proof = proof.Stronger(b.Confidence)
	}
	if !proof.Valid() {
		return nil
	}
	return ir.TypeSet{{Intrinsic: kind, Confidence: proof.Weaker(ir.Constrained)}}
}

func scalar(ts ir.TypeSet) ir.Type {
	if len(ts) == 1 && len(ts[0].Layers) == 0 && !ts[0].Nullable {
		return ts[0]
	}
	return ir.Type{}
}

// +spec=An update can preserve a numeric induction variable. Its own
// back edge supplies no evidence and every other definition must agree.
// +link=component://docs/analysis.md#表达式类型
func (v *valueResolver) numericUpdate(site ir.ExpressionKey, expr ir.ValueExpr, read inference.ReadType) (ir.TypeSet, error) {
	sources := v.graph.ValueSources(ir.SourceLocation{Path: site.Path, Span: expr.Input})
	if err := v.graph.Values.Charge(len(sources)); err != nil {
		return nil, err
	}
	confidence := ir.Constrained
	number := func(at ir.Span) bool {
		t := scalar(read(ir.ExpressionKey{Path: site.Path, Span: at}))
		if t.Intrinsic != ir.Number {
			return false
		}
		confidence = confidence.Weaker(t.Confidence)
		return true
	}
	seed := false
	for _, source := range sources {
		if source == site.Span {
			continue
		}
		if !number(source) {
			return nil, nil
		}
		seed = true
	}
	if !seed || expr.Alternative.End != 0 && !number(expr.Alternative) {
		return nil, nil
	}
	return ir.TypeSet{{Intrinsic: ir.Number, Confidence: confidence}}, nil
}

// +spec=Keep the original empty literal unchanged. Every load depends
// on its own reaching insertions, including operands with pending types.
// +link=component://docs/analysis.md#数组元素类型
func (v *valueResolver) arrayAtLoad(site ir.ExpressionKey, read inference.ReadType) (ir.TypeSet, bool, error) {
	items, ok := v.arrayLoads[site]
	if !ok {
		var err error
		items, ok, err = flow.ElementSources(v.graph, site)
		if err != nil || !ok {
			return nil, false, err
		}
		if v.arrayLoads == nil {
			v.arrayLoads = map[ir.ExpressionKey][]ir.ArrayElement{}
		}
		v.arrayLoads[site] = items
	}
	if len(items) == 0 {
		return unknownArray(ir.Constrained), true, nil
	}
	t, err := v.arrayValue(site.Path, items, read)
	return t, true, err
}

// +spec=Read all elements as solver dependencies, including those after an
// unknown element. A spread must prove synchronous iteration.
// +link=component://docs/analysis.md#数组元素类型
func (v *valueResolver) arrayValue(path string, elements []ir.ArrayElement, read inference.ReadType) (ir.TypeSet, error) {
	if err := v.graph.Values.Charge(len(elements)); err != nil {
		return nil, err
	}
	parts := make([]ir.Type, len(elements))
	for i, item := range elements {
		candidates := read(ir.ExpressionKey{Path: path, Span: item.Span})
		if len(candidates) == 1 {
			parts[i] = v.joinOperand(path, item.Span, candidates[0])
			if item.Spread {
				t, err := v.apparentType(parts[i], read)
				if err != nil {
					return nil, err
				}
				parts[i] = t
			}
		}
	}
	t, err := v.projection(read).ArrayLiteral(elements, parts)
	if err != nil || !t.Known() {
		return nil, err
	}
	if len(elements) > 1 {
		return v.commonRecord(t)
	}
	return ir.TypeSet{t}, nil
}

func wrappedBy(t ir.Type, layer ir.TypeLayer) bool {
	return len(t.Layers) > 0 && t.Layers[0] == layer
}

func (v *valueResolver) projection(read inference.ReadType) types.Projection {
	p := types.Projection{
		Library: v.library,
		EmptyAlternative: func(site, part ir.ExpressionKey) bool {
			if site.Path == "" || site.Path != part.Path {
				return false
			}
			choice := v.files[site.Path].Values.Values[site.Span]
			if choice.Op != ir.ChoiceValue || part.Span != choice.Input && part.Span != choice.Alternative {
				return false
			}
			obj, ok := v.objectLiteral(part)
			return ok && len(obj.Fields) == 0
		},
		OmittedProperty: func(site ir.ExpressionKey, name string) bool {
			obj, ok := v.objectLiteral(site)
			_, written := obj.Fields[name]
			return ok && !written && len(obj.Spreads) == 0
		},
		PropertyConstraints: func(id ir.SymbolID) (ir.SlotConstraints, error) { return v.propertyConstraints(id, read) },
		Property: func(site ir.ExpressionKey, t ir.Type, name string) (ir.Type, error) {
			// An index signature permits a key but cannot establish its presence.
			lookup := v.inference()
			lookup.Member = v.selectNamedProperty
			selected, err := lookup.Lookup(t, name, read)
			if err != nil || !selected.Known {
				return ir.Type{}, err
			}
			if site.Path != "" {
				selected, err = v.atMemberRead(site, t, name, selected)
				if err != nil {
					return ir.Type{}, err
				}
			}
			return v.memberResult(selectUse(v.files, selected, pkg.Reads), ir.MemberValue, ir.SourceLocation{}, read)
		},
		Await:     func(t ir.Type, protocol string) (ir.Type, error) { return v.await(t, protocol, read) },
		Parameter: func(base ir.Type, slot int) (ir.Type, error) { return v.functionParameter(base, slot, read) },
		Result:    func(base ir.Type) (ir.Type, error) { return v.signatureResult(base, read) },
		CallbackSignature: func(key ir.ExpressionKey) (ir.Type, error) {
			return v.operandSignature(v.files[key.Path], key.Span, read)
		},
		IndexValue: func(t ir.Type, key ir.IntrinsicType) (ir.Type, error) { return v.indexValue(t, key, read) },
		Read:       func(key ir.ExpressionKey) (ir.Type, error) { return v.readType(key, read) },
		Charge:     v.graph.Values.Charge,
		Arity:      func(site ir.SourceLocation) int { return len(v.files[site.Path].Values.TypeArguments[site.Span]) },
	}
	p.Iterate = func(t ir.Type) (ir.Type, error) {
		model := v.library.Types[t.Intrinsic]
		return v.instantiate(model.Iteration, types.LibraryBindings(t), read)
	}
	return p
}

// +spec=Await each union branch before joining. A custom protocol
// member can change the result and blocks plain-value propagation.
// +link=component://docs/analysis.md#类型求值
func (v *valueResolver) await(input ir.Type, protocolName string, read inference.ReadType) (ir.Type, error) {
	return v.projection(read).Distribute(input, func(part ir.Type) (ir.Type, error) {
		if wrappedBy(part, ir.PromiseLayer) {
			return types.Awaited(part, v.graph.Values.Charge)
		}
		if protocolName == "" || part.IsUnknown() || part.IsExternal() || part.Parameter.Valid() {
			return ir.Type{}, nil
		}
		protocol, err := v.inference().Lookup(part, protocolName, read)
		if err != nil || !protocol.Known || protocol.HasResult() {
			return ir.Type{}, err
		}
		return part, nil
	})
}

func (v *valueResolver) apply(f ir.Facts, expr ir.ValueExpr, input ir.Type, read inference.ReadType, member inference.ReadMember) (ir.Type, error) {
	switch expr.Op {
	case ir.IntrinsicValue, ir.ComputedType, ir.NamedType, ir.ObjectType, ir.FunctionType, ir.TypeQuery, ir.ConstructedType, ir.CompoundType:
		return v.declared(f, expr, read)
	case ir.AliasValue, ir.DefaultValue:
		if expr.Nullable {
			input.Nullable = true
			input.Confidence = input.Confidence.Weaker(ir.Constrained)
		}
		return input, nil
	case ir.ElementValue, ir.IterationValue, ir.BindingElement, ir.BindingSuffix, ir.IndexedValue:
		input, err := v.apparentType(input, read)
		if err != nil {
			return ir.Type{}, err
		}
		if expr.Op == ir.BindingSuffix {
			return v.evaluation(read).BindingSuffix(input, expr.Position)
		}
		p := v.projection(read)
		switch expr.Op {
		case ir.IterationValue:
			return p.Yield(input, expr.Iteration)
		case ir.BindingElement:
			return p.Binding(input, expr.Position)
		case ir.IndexedValue:
			return p.Index(input, expr.Position)
		}
		index := read(ir.ExpressionKey{Path: f.Path, Span: expr.Selector})
		if len(index) == 0 || len(index) == 1 && index[0].IsExternal() {
			return v.opaqueIndexRead(f, expr.Selector, input, read)
		}
		if len(index) != 1 || index[0].Nullable {
			return ir.Type{}, nil
		}
		return p.Distribute(index[0], func(key ir.Type) (ir.Type, error) {
			return v.indexedRead(ir.ExpressionKey{Path: f.Path, Span: expr.Input}, input, key, read)
		})
	case ir.AwaitValue:
		return v.await(input, expr.Name, read)
	case ir.MemberValue:
		selected := member(v.memberKey(f, expr))
		return v.memberResult(selectUse(v.files, selected, pkg.Reads), expr.Op, ir.SourceLocation{}, read)
	}
	return ir.Type{}, nil
}

// +spec=Each alternative of a computed key must admit a read. A known
// literal can select a named field while an open key needs an index signature.
// +link=component://docs/analysis.md#索引签名
func (v *valueResolver) indexedRead(site ir.ExpressionKey, input, index ir.Type, read inference.ReadType) (ir.Type, error) {
	if index.Nullable || (index.Intrinsic != ir.Number && index.Intrinsic != ir.String) || len(index.Layers) != 0 {
		return ir.Type{}, nil
	}
	input.Confidence = input.Confidence.Weaker(index.Confidence)
	key := index.Literal
	if key != nil && key.Kind == "number" {
		if pos, err := strconv.Atoi(key.Value); err == nil {
			return v.projection(read).Index(input, pos)
		}
	}
	if key != nil && key.Kind == "string" && key.Value != "" {
		selected, err := v.inference().Lookup(input, key.Value, read)
		if err != nil {
			return ir.Type{}, err
		}
		selected, err = v.atMemberRead(site, input, key.Value, selected)
		if err != nil {
			return ir.Type{}, err
		}
		return v.memberResult(selectUse(v.files, selected, pkg.Reads), ir.MemberValue, ir.SourceLocation{}, read)
	}
	return v.projection(read).Key(input, index.Intrinsic)
}

func (v *valueResolver) memberKey(f ir.Facts, expr ir.ValueExpr) inference.MemberKey {
	key := inference.MemberKey{Receiver: ir.ExpressionKey{Path: f.Path, Span: expr.Input}, Selector: expr.Selector, Name: expr.Name}
	if f.Values != nil {
		switch f.Values.Values[expr.Input].Op {
		case ir.ArrayValue, ir.MethodResult:
			if v.fixedArrayMember(expr.Name) {
				key.Receiver.Role = ir.ArrayReceiver
			}
		}
	}
	return key
}

// +spec=Only the selected library signature or the literal proves the
// outer array. Its element remains a separate, independently demanded fact.
// +link=component://docs/analysis.md#数组元素类型
func (v *valueResolver) arrayReceiver(site ir.ExpressionKey, read inference.ReadType, member inference.ReadMember) (ir.TypeSet, error) {
	site.Role = ir.ExpressionType
	shape, ready := v.arrayShape(v.files[site.Path], site.Span, member)
	if !ready || shape != nil {
		return shape, nil
	}
	return read(site), nil
}

func (v *valueResolver) outerArray(site ir.ExpressionKey, member inference.ReadMember) ir.TypeSet {
	if site.Role != ir.ExpressionType || v.files[site.Path].Values == nil {
		return nil
	}
	if _, ok := v.arrayLoads[site]; ok {
		return unknownArray(ir.Constrained)
	}
	shape, _ := v.arrayShape(v.files[site.Path], site.Span, member)
	return shape
}

// Wait for method selection before demanding a full call result. A fixed
// member of an array never needs to evaluate the mapper's return value.
func (v *valueResolver) arrayShape(f ir.Facts, at ir.Span, member inference.ReadMember) (shape ir.TypeSet, ready bool) {
	expr := f.Values.Values[at]
	switch expr.Op {
	case ir.ArrayValue:
	case ir.MethodResult:
		if _, bound := v.graph.Callables[ir.SourceLocation{Path: f.Path, Span: expr.Selector}]; bound {
			return nil, true
		}
		selected := member(v.memberKey(f, expr))
		if !selected.Known {
			return nil, false
		}
		if !selected.BuiltinMethod {
			return nil, true
		}
		method, _, _ := v.libraryMember(selected.Receiver, expr.Name)
		if !wrappedBy(method.Result(), ir.ArrayLayer) {
			return nil, true
		}
		return unknownArray(ir.Constrained.Weaker(selected.Receiver.Confidence)), true
	default:
		return nil, true
	}
	return unknownArray(ir.Constrained), true
}

func unknownArray(confidence ir.Confidence) ir.TypeSet {
	return ir.TypeSet{types.ArrayOf(ir.Type{Intrinsic: ir.Unknown, Confidence: confidence})}
}

// +spec=Preserve the operator across a member chain. If a contributing
// declaration has no result proof, its sibling cannot stand in for it.
// +link=component://docs/languages.md
func (v *valueResolver) memberResult(selected ir.Selection, op ir.ValueOp, call ir.SourceLocation, read inference.ReadType) (ir.Type, error) {
	if writes := selected.Writes; writes != nil {
		values, err := v.joinValueTypes(writes.Path, writes.Sites, flowJoin, read)
		if err != nil || len(values) != 1 {
			return ir.Type{}, err
		}
		if !writes.Initial {
			return values[0], nil
		}
		selected.Writes = writes.Prior
		initial, err := v.memberResult(selected, op, call, read)
		if err != nil || !initial.Known() {
			return ir.Type{}, err
		}
		return types.Join([]ir.Type{initial, values[0]}), nil
	}
	if len(selected.Parts) == 0 {
		if field := selected.BuiltinProperty; field != nil {
			t, err := v.instantiate(*field, types.LibraryBindings(selected.Receiver), read)
			t.Confidence = t.Confidence.Weaker(selected.Receiver.Confidence)
			return t, err
		}
		if selected.Operand.Path != "" {
			t, err := v.readType(selected.Operand, read)
			if err != nil {
				return ir.Type{}, err
			}
			t, err = v.instantiate(t, selected.Receiver.Bindings, read)
			t.Confidence = t.Confidence.Weaker(selected.Receiver.Confidence)
			return t, err
		}
		if len(selected.Members) != 1 {
			return ir.Type{}, nil
		}
		return v.memberType(selected.Members[0].BindingTarget, selected.Receiver, op, call, read)
	}
	parts := make([]ir.Type, 0, len(selected.Parts))
	for _, part := range selected.Parts {
		t, err := v.memberResult(part, op, call, read)
		if err != nil || !t.Known() {
			return ir.Type{}, err
		}
		// Nested literals widen in the context of the same parent property.
		if selected.Receiver.Fresh && part.Operand.Path != "" {
			t = v.joinOperand(part.Operand.Path, part.Operand.Span, t)
		}
		parts = append(parts, t)
	}
	if selected.Optional {
		parts = append(parts, ir.Type{Intrinsic: ir.Undefined, Confidence: selected.Receiver.Confidence})
	}
	if len(parts) == 1 {
		return parts[0], nil
	}
	return types.Compose(selected.PartsKind(), parts), nil
}

func (v *valueResolver) memberType(target bindingTarget, receiver ir.Type, op ir.ValueOp, call ir.SourceLocation, read inference.ReadType) (ir.Type, error) {
	if !target.IsDeclaration() {
		return ir.Type{}, nil
	}
	owner := v.files[target.Path]
	if owner.Values == nil {
		return ir.Type{}, nil
	}
	d := owner.Declarations[target.Declaration]
	frames, err := v.receiverBindings(receiver, target.Ref)
	if err != nil {
		return ir.Type{}, err
	}
	getter := accessor(d) == "get"
	if op != ir.MethodResult && !getter && (d.Kind == "method" || d.Callable) {
		return v.functionType(target, frames), nil
	}
	frames = append(v.callBindings(target.Ref, call), frames...)
	var t ir.Type
	if op == ir.MethodResult || getter {
		t, err = v.functionResult(target.Ref, frames, read)
	} else {
		key := ir.DeclarationTypeKey(target.Path, d.NameSpan)
		if init, ok := owner.Values.FieldInitializers[d.NameSpan]; ok && !owner.Values.HasOperand(d.NameSpan) {
			key = ir.ExpressionKey{Path: target.Path, Span: init}
		}
		if value := read(key); len(value) == 1 {
			t, err = v.instantiate(value[0], frames, read)
		}
	}
	t.Confidence = t.Confidence.Weaker(target.Confidence)
	return t, err
}

// Calls and type queries depend on the same declared or inferred result.
// Only an actual call supplies a call-site substitution.
func (v *valueResolver) functionResult(ref ir.Ref, frames ir.TypeMapper, read inference.ReadType) (ir.Type, error) {
	sig, _, err := v.signature(ref, resultType, read)
	if err != nil {
		return ir.Type{}, err
	}
	if result := sig.Result(); result.Known() {
		return v.instantiate(result, frames, read)
	}
	name := v.files[ref.Path].Declarations[ref.Declaration].NameSpan
	if _, ok := v.graph.Flow[ref.Path].Functions[name]; !ok {
		return ir.Type{}, nil
	}
	result, err := v.readType(ir.ResultKey(ref.Path, name), read)
	if err != nil {
		return ir.Type{}, err
	}
	return v.instantiate(result, frames, read)
}
