package module

import (
	"context"

	"github.com/compforge/codegraph/internal/analysis/inference"
	"github.com/compforge/codegraph/internal/analysis/types"

	"github.com/compforge/codegraph/internal/ir"
)

func (r Rules) values(ctx context.Context, g *ir.Graph, limit int) *valueResolver {
	return &valueResolver{moduleBinder: moduleBinder{ctx, g.Scope.Files, limit, &NamespaceIndex{g.Index, r.Policy}}, graph: g, library: r.Library}
}

func (v *valueResolver) inference() inference.Analysis {
	return inference.Analysis{
		Values: &v.graph.Values, Selections: v.graph.Selections,
		Expression: v.infer, Member: v.selectProperty,
	}
}

func (r Rules) GuardOperands(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	resolver := r.values(ctx, g, limit)
	solver := resolver.inference()
	for _, path := range paths {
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
				if guard == nil || guard.Kind != ir.InstanceOf || guard.Operand.End == 0 {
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
			roots = append(roots, inference.MemberKey{Receiver: ir.ExpressionKey{Path: f.Path, Span: span}, Selector: token, Name: name})
		}
		for _, i := range g.MemberUses[path] {
			ref := f.References[i]
			demand(ref.Span, ref.Name)
		}
		for call := range f.CandidateCalls {
			demand(call.CalleeSpan(), call.Name)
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
	inheritedProperties map[ir.Ref]map[string]bool
	library             ir.Library
	moduleBinder
	graph *ir.Graph
}

// +spec=Only solve explicit value operands from the adapter. Missing
// operands stay unknown. SDK-selected declarations arrive as selections.
// +link=component://docs/pass.md#成员读取的推导需求
func (v *valueResolver) infer(site ir.ExpressionKey, read inference.ReadType, _ inference.ReadMember) (ir.TypeSet, error) {
	if t := v.graph.Narrowed[site.Path][site.Span]; t.Known() {
		return ir.TypeSet{t}, nil
	}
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
	}
	switch expr.Op {
	case ir.ValueName:
		at := ir.SourceLocation{Path: site.Path, Span: site.Span}
		b := v.graph.Names[at]
		if b.ValueSite.Path == site.Path && !f.Values.HasOperand(b.ValueSite.Span) {
			if sources := v.graph.ValueSources(at); len(sources) > 0 {
				return v.joinWrites(site.Path, sources, read)
			}
		}
		return v.bindingType(b, read), nil
	case ir.AliasValue:
		return read(ir.ExpressionKey{Path: site.Path, Span: expr.Input}), nil
	case ir.NamedType, ir.ConstructedType:
		t, err := v.instance(f, expr)
		if err != nil || !t.Known() {
			return nil, err
		}
		return ir.TypeSet{t}, nil
	}
	return nil, nil
}

// Read all reaching writes before publishing a join, including dependencies
// that may still be pending in this fixed point.
func (v *valueResolver) joinWrites(path string, sites []ir.Span, read inference.ReadType) (ir.TypeSet, error) {
	if err := v.graph.Values.Charge(len(sites)); err != nil {
		return nil, err
	}
	parts := make([]ir.Type, 0, len(sites))
	for _, at := range sites {
		if ts := read(ir.ExpressionKey{Path: path, Span: at}); len(ts) == 1 {
			parts = append(parts, ts[0])
		}
	}
	if len(parts) != len(sites) {
		return nil, nil
	}
	return ir.TypeSet{types.Join(parts)}, nil
}

// +why=Annotations use the definition scope. Construction requires a single
// class at the call site, even when a same-named function is also visible.
func (v *valueResolver) instance(f ir.Facts, expr ir.ValueExpr) (ir.Type, error) {
	space := ir.TypeSpace
	var targets []bindingTarget
	if expr.Op == ir.ConstructedType {
		space = ir.ValueSpace
		targets = v.graph.Names[ir.SourceLocation{Path: f.Path, Span: expr.Input}].Targets
	} else {
		b, err := v.resolveName(f, expr.Name, expr.Qualifier, expr.Input, typeDeclarations)
		if err != nil {
			return ir.Type{}, err
		}
		targets = b.Targets
	}
	if len(targets) == 0 && v.externalType(f, expr, space) {
		return ir.Type{Intrinsic: ir.External, Confidence: ir.Constrained}, nil
	}
	if len(targets) != 1 || !targets[0].IsDeclaration() {
		return ir.Type{}, nil
	}
	target := targets[0]
	if v.files[target.Path].Declarations[target.Declaration].Kind != "class" {
		return ir.Type{}, nil
	}
	t := ir.Type{Symbol: v.namespaces.SymbolOf(target.Ref).ID, Confidence: target.Confidence}
	if expr.Op == ir.ConstructedType {
		t.Confidence = t.Confidence.Weaker(ir.Constrained)
	}
	return t, nil
}

func wrappedBy(t ir.Type, layer ir.TypeLayer) bool {
	return len(t.Layers) > 0 && t.Layers[0] == layer
}
