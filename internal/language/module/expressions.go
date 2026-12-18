package module

import (
	"context"
	"strconv"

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
		Expression: v.infer, Member: v.selectProperty, Apparent: v.apparentReceiver,
	}
}

func (r Rules) GuardOperands(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	solver := r.values(ctx, g, limit).inference()
	for _, path := range paths {
		if len(g.Flow[path].Operands) == 0 {
			continue
		}
		for site := range g.Flow[path].Operands {
			if err := solver.Solve(ctx, ir.ExpressionKey{Path: path, Span: site}); err != nil {
				return err
			}
		}
		// Bind before joining paths. Two different spellings or source sites
		// may test the same class, while a shadowed name may not.
		for _, block := range g.Flow[path].Blocks {
			for _, edge := range block.Successors {
				guard := edge.Guard
				if guard == nil || guard.Kind != ir.InstanceOf {
					continue
				}
				values := g.Values.Read(ir.ExpressionKey{Path: path, Span: guard.Operand})
				if len(values) == 1 && len(values[0].Layers) == 1 && wrappedBy(values[0], ir.ClassValueLayer) {
					guard.Class = &values[0]
				}
			}
		}
	}
	return ctx.Err()
}

// +spec=Only selected uses and annotations seed joint inference. A selector
// and its enclosing expression share the same receiver proof at the use.
// +link=component://docs/compiler.md#固定点求解
func (r Rules) Inference(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	solver := r.values(ctx, g, limit).inference()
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
			roots = append(roots, inference.MemberKey{Receiver: ir.ExpressionKey{Path: path, Span: span}, Selector: token, Name: name})
		}
		for _, i := range g.MemberUses[path] {
			ref := f.References[i]
			demand(ref.Span, ref.Name)
		}
		for call := range f.CandidateCalls {
			demand(call.NameSpan, call.Name)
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
	library ir.Library
	moduleBinder
	graph *ir.Graph
}

// Both annotated call receivers and member reads ask for the type at
// the source of the expression. The shared worklist records dependencies.
func (v *valueResolver) infer(site ir.ExpressionKey, read inference.ReadType, member inference.ReadMember) (ir.TypeSet, error) {
	switch site.Role {
	case ir.TypeBound:
		return v.typeBound(site, read)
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
		return v.joinValueTypes(site.Path, fn.Returns, fn.Async, read)
	}
	if t := v.graph.Narrowed[site.Path][site.Span]; t.Known() {
		return ir.TypeSet{t}, nil
	}
	candidates, err := v.inferValue(site, read, member)
	if err != nil || len(candidates) != 1 {
		return candidates, err
	}
	if candidates[0].Expression == nil && candidates[0].Compound == nil {
		return candidates, nil
	}
	t, err := v.evaluate(candidates[0], read)
	if err != nil || !t.Known() {
		return nil, err
	}
	if t.Compound == nil || len(v.graph.Conditions[site.Path]) == 0 {
		return ir.TypeSet{t}, nil
	}
	narrowed, err := v.narrow(site, t)
	if err != nil {
		return nil, err
	}
	return ir.TypeSet{narrowed}, nil
}

func (v *valueResolver) inferValue(site ir.ExpressionKey, read inference.ReadType, member inference.ReadMember) (ir.TypeSet, error) {
	f := v.files[site.Path]
	expr, guard := v.graph.Flow[site.Path].Operands[site.Span]
	if site.Role == ir.DeclarationType || !guard {
		if f.Values == nil {
			return nil, nil
		}
		expr = f.Values.Values[site.Span]
		if _, ok := f.Values.Contexts[site.Span]; ok && expr.Op == 0 {
			return read(ir.ExpectedTypeKey(site.Path, site.Span)), nil
		}
	}
	// Namespace imports have no instance type to propagate.
	if expr.Op == ir.MethodResult || expr.Op == ir.CallResult {
		if targets := v.directCallees(f, expr); len(targets) != 0 {
			t, err := v.resultType(targets, ir.Type{}, ir.CallResult, ir.SourceLocation{Path: f.Path, Span: expr.Application}, read)
			if err != nil || !t.Known() {
				return nil, err
			}
			return ir.TypeSet{t}, nil
		}
	}
	if expr.Op == ir.ValueName || expr.Op == ir.MemberValue {
		if b, ok := v.graph.Names[ir.SourceLocation{Path: f.Path, Span: site.Span}]; ok {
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
	case ir.AssertedValue:
		t, err := v.readType(ir.ExpressionKey{Path: f.Path, Span: expr.Application, Role: ir.TypeArgument}, read)
		if err != nil || !t.Known() {
			return nil, err
		}
		t.Confidence = t.Confidence.Weaker(ir.Constrained)
		return ir.TypeSet{t}, nil
	case ir.ArrayValue:
		return v.arrayValue(site.Path, f.Values.Elements[site.Span], read)
	case ir.ChoiceValue:
		return v.joinValueTypes(site.Path, []ir.Span{expr.Input, expr.Alternative}, false, read)
	case ir.AliasValue, ir.ElementValue, ir.MemberValue, ir.MethodResult, ir.AwaitValue, ir.IterationValue, ir.BindingElement, ir.IndexedValue:
		inputs := read(ir.ExpressionKey{Path: site.Path, Span: expr.Input})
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

// +spec=Read all elements as solver dependencies, including those after an
// unknown element. A spread must supply an array in its own right.
// +link=component://docs/analysis.md#数组元素类型
func (v *valueResolver) arrayValue(path string, elements []ir.ArrayElement, read inference.ReadType) (ir.TypeSet, error) {
	if err := v.graph.Values.Charge(len(elements)); err != nil {
		return nil, err
	}
	parts := make([]ir.Type, len(elements))
	for i, item := range elements {
		candidates := read(ir.ExpressionKey{Path: path, Span: item.Span})
		if len(candidates) == 1 {
			parts[i] = candidates[0]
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
	return ir.TypeSet{t}, nil
}

func wrappedBy(t ir.Type, layer ir.TypeLayer) bool {
	return len(t.Layers) > 0 && t.Layers[0] == layer
}

func (v *valueResolver) projection(read inference.ReadType) types.Projection {
	p := types.Projection{
		CallbackResult: func(key ir.ExpressionKey) (ir.Type, error) {
			return v.callbackResult(v.files[key.Path], key.Span, read)
		},
		IndexValue: func(t ir.Type, key ir.IntrinsicType) (ir.Type, error) { return v.indexValue(t, key, read) },
		Read:       func(key ir.ExpressionKey) (ir.Type, error) { return v.readType(key, read) },
		Charge:     v.graph.Values.Charge,
		Arity:      func(site ir.SourceLocation) int { return len(v.files[site.Path].Values.TypeArguments[site.Span]) },
	}
	p.Iterate = func(t ir.Type) (ir.Type, error) {
		model := v.library.Types[t.Intrinsic]
		return v.instantiate(model.Iteration, libraryBindings(t), read)
	}
	return p
}

func (v *valueResolver) apply(f ir.Facts, expr ir.ValueExpr, input ir.Type, read inference.ReadType, member inference.ReadMember) (ir.Type, error) {
	switch expr.Op {
	case ir.IntrinsicValue, ir.ComputedType, ir.NamedType, ir.ObjectType, ir.FunctionType, ir.TypeQuery, ir.ConstructedType, ir.CompoundType:
		return v.declared(f, expr, read)
	case ir.ReceiverValue:
		owner := ir.EnclosingDeclaration(f, expr.Input)
		if owner < 0 || f.Declarations[owner].Kind != "class" || f.Declarations[owner].NameSpan != expr.Input {
			return ir.Type{}, nil
		}
		class := ir.DeclarationRef(f.Path, owner)
		return ir.Type{Symbol: v.namespaces.SymbolOf(class).ID, Confidence: ir.Constrained, Layers: expr.Layers}, nil
	case ir.AliasValue:
		if expr.Nullable {
			input.Confidence = input.Confidence.Weaker(ir.Constrained)
		}
		return input, nil
	case ir.ElementValue, ir.IterationValue, ir.BindingElement, ir.IndexedValue:
		input, err := v.apparentType(input, read)
		if err != nil {
			return ir.Type{}, err
		}
		p := v.projection(read)
		switch expr.Op {
		case ir.IterationValue:
			return p.Element(input)
		case ir.BindingElement:
			return p.Binding(input, expr.Position)
		case ir.IndexedValue:
			return p.Index(input, expr.Position)
		}
		index := read(ir.ExpressionKey{Path: f.Path, Span: expr.Selector})
		if len(index) != 1 || (index[0].Intrinsic != ir.Number && index[0].Intrinsic != ir.String) || len(index[0].Layers) != 0 {
			return ir.Type{}, nil
		}
		input.Confidence = input.Confidence.Weaker(index[0].Confidence)
		key := index[0].Literal
		if key != nil && key.Kind == "number" {
			if pos, err := strconv.Atoi(key.Value); err == nil {
				return p.Index(input, pos)
			}
		}
		if key != nil && key.Kind == "string" && key.Value != "" {
			selected, err := v.inference().Lookup(input, key.Value, read)
			if err != nil {
				return ir.Type{}, err
			}
			return v.memberResult(selectUse(v.files, selected, pkg.Reads), ir.MemberValue, ir.SourceLocation{}, read)
		}
		return p.Key(input, index[0].Intrinsic)
	case ir.AwaitValue:
		if !wrappedBy(input, ir.PromiseLayer) {
			return ir.Type{}, nil
		}
		return types.Awaited(input, v.graph.Values.Charge)
	case ir.MethodResult:
		if input.Parameter.Owner.Path != "" {
			apparent, err := v.apparentType(input, read)
			if err != nil {
				return ir.Type{}, err
			}
			input = apparent
		}
		return v.methodResult(f, input, expr, read, member)
	case ir.MemberValue:
		return v.memberResult(selectUse(v.files, member(memberKey(f, expr)), pkg.Reads), expr.Op, ir.SourceLocation{}, read)
	}
	return ir.Type{}, nil
}

// A namespace-qualified function has member syntax but a direct import
// binding. Instance calls require receiver selection instead.
func (v *valueResolver) directCallees(f ir.Facts, expr ir.ValueExpr) []bindingTarget {
	at := expr.Input
	if expr.Op == ir.MethodResult {
		at = expr.Selector
	}
	b := v.graph.Callables[ir.SourceLocation{Path: f.Path, Span: at}]
	if expr.Op == ir.CallResult || b.Basis == "imported_binding" {
		return b.Targets
	}
	return nil
}

func memberKey(f ir.Facts, expr ir.ValueExpr) inference.MemberKey {
	return inference.MemberKey{Receiver: ir.ExpressionKey{Path: f.Path, Span: expr.Input}, Selector: expr.Selector, Name: expr.Name}
}

func (v *valueResolver) methodResult(f ir.Facts, input ir.Type, expr ir.ValueExpr, read inference.ReadType, member inference.ReadMember) (ir.Type, error) {
	if model, ok := v.libraryMethod(input, expr.Name); ok {
		return v.libraryResult(f, input, expr, model, read)
	}
	return v.memberResult(selectUse(v.files, member(memberKey(f, expr)), pkg.Calls), expr.Op, ir.SourceLocation{Path: f.Path, Span: expr.Application}, read)
}

// +spec=Preserve the operator across a member chain. If a contributing
// declaration has no result proof, its sibling cannot stand in for it.
// +link=component://docs/languages.md
func (v *valueResolver) memberResult(selected ir.Selection, op ir.ValueOp, call ir.SourceLocation, read inference.ReadType) (ir.Type, error) {
	if len(selected.Parts) == 0 {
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
		return v.resultType([]bindingTarget{selected.Members[0].BindingTarget}, selected.Receiver, op, call, read)
	}
	parts := make([]ir.Type, 0, len(selected.Parts))
	for _, part := range selected.Parts {
		t, err := v.memberResult(part, op, call, read)
		if err != nil || !t.Known() {
			return ir.Type{}, err
		}
		parts = append(parts, t)
	}
	if len(parts) == 1 {
		return parts[0], nil
	}
	return types.Compose(selected.Receiver.Compound.Kind, parts), nil
}

func (v *valueResolver) resultType(targets []bindingTarget, receiver ir.Type, op ir.ValueOp, call ir.SourceLocation, read inference.ReadType) (ir.Type, error) {
	if len(targets) != 1 || !targets[0].IsDeclaration() {
		return ir.Type{}, nil
	}
	target := targets[0]
	owner := v.files[target.Path]
	if owner.Values == nil {
		return ir.Type{}, nil
	}
	d := owner.Declarations[target.Declaration]
	frames := v.bindings(receiver, target.Ref, call)
	var t ir.Type
	var err error
	switch {
	case op == ir.CallResult || op == ir.MethodResult || accessor(d) == "get":
		t, err = v.functionResult(target.Ref, frames, read)
	case op == ir.ComputedType && d.Kind == "method":
		// An indexed method keeps the signature and the receiver bindings.
		return ir.Type{Symbol: v.namespaces.SymbolOf(target.Ref).ID, Bindings: frames, Confidence: target.Confidence.Weaker(ir.Constrained)}, nil
	default:
		if value := read(ir.DeclarationTypeKey(target.Path, d.NameSpan)); len(value) == 1 {
			t, err = v.instantiate(value[0], frames, read)
		}
	}
	t.Confidence = t.Confidence.Weaker(target.Confidence)
	return t, err
}

// Calls and type queries depend on the same declared or inferred result.
// Only an actual call supplies a call-site substitution.
func (v *valueResolver) functionResult(ref ir.Ref, frames ir.TypeMapper, read inference.ReadType) (ir.Type, error) {
	if result := v.graph.Signatures[ref].Result(); result.Known() {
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
