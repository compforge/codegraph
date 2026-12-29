package module

import (
	"context"

	"github.com/compforge/codegraph/internal/compiler/analysis/inference"
	"github.com/compforge/codegraph/internal/compiler/analysis/types"
	"github.com/compforge/codegraph/internal/ir"
)

func (r Rules) values(ctx context.Context, g *ir.Graph, limit int) *valueResolver {
	return &valueResolver{moduleBinder: moduleBinder{ctx: ctx, files: g.Scope.Files, limit: limit, namespaces: &NamespaceIndex{g.Index, r.Policy}}, graph: g}
}

// MemberLookup resolves a known receiver when the adapter lacks a direct
// declaration proof. The lookup and its caches belong to this build.
func (r Rules) MemberLookup(ctx context.Context, g *ir.Graph, limit int) inference.MemberRule {
	return r.values(ctx, g, limit).selectProperty
}

func (r Rules) GuardOperands(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	resolver := r.values(ctx, g, limit)
	for _, path := range paths {
		for site := range g.Preparation.GuardFlows[path].Operands {
			if err := inference.Solve(ctx, &g.Values, ir.ExpressionKey{Path: path, Span: site}, resolver.infer); err != nil {
				return err
			}
		}
		// Bind before joining paths. Two different spellings or source sites
		// may test the same class, while a shadowed name may not.
		for _, block := range g.Preparation.GuardFlows[path].Blocks {
			for _, edge := range block.Successors {
				guard := edge.Guard
				if guard == nil || guard.Operand.End == 0 {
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

// +spec=Only selected uses and annotations seed receiver inference. A selector
// and its enclosing expression share the same receiver proof at the use.
// +link=component://docs/compiler/pipeline.md#成员读取的推导需求
func (r Rules) Inference(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	if err := inference.PlanMemberReads(ctx, g, paths); err != nil {
		return err
	}
	resolver := r.values(ctx, g, limit)
	for _, path := range paths {
		f := g.Scope.Files[path]
		if f.Values == nil && len(g.Preparation.Narrowed[path]) == 0 {
			continue
		}
		var roots []inference.MemberKey
		demand := func(token ir.Span, name string) {
			span, ok := f.MemberReceivers[token]
			if !ok {
				return
			}
			if _, narrowed := g.Preparation.Narrowed[path][span]; !narrowed && !f.Values.HasOperand(span) {
				return
			}
			roots = append(roots, inference.MemberKey{Receiver: ir.ExpressionKey{Path: f.Path, Span: span}, Selector: token, Name: name})
		}
		for _, i := range g.Preparation.MemberUses[path] {
			ref := f.References[i]
			demand(ref.Span, ref.Name)
		}
		for call := range g.Scope.Resolution.CandidateCalls(f) {
			demand(call.CalleeSpan(), call.Name)
			for _, hint := range call.Targets {
				if hint.Annotation.End > hint.Annotation.Start {
					if err := inference.Solve(ctx, &g.Values, ir.ExpressionKey{Path: path, Span: hint.Annotation}, resolver.infer); err != nil {
						return err
					}
				}
			}
		}
		if err := inference.SolveMembers(ctx, g, roots, resolver.infer, resolver.selectProperty); err != nil {
			return err
		}
	}
	return ctx.Err()
}

type valueResolver struct {
	moduleBinder
	graph *ir.Graph
}

// +spec=Only solve explicit value operands from the adapter. Missing
// operands stay unknown. SDK-selected declarations arrive as selections.
// +link=component://docs/compiler/pipeline.md#成员读取的推导需求
func (v *valueResolver) infer(site ir.ExpressionKey, read inference.ReadType) (ir.TypeSet, error) {
	f := v.files[site.Path]
	if t := v.graph.Preparation.Narrowed[site.Path][site.Span]; site.Role == ir.ExpressionType && t.Known() {
		return ir.TypeSet{t}, nil
	}
	guard, guarded := v.graph.Preparation.GuardFlows[site.Path].Operands[site.Span]
	var expr ir.ValueExpr
	switch {
	case site.Role == ir.ExpressionType && guarded:
		expr = guard
	case f.Values == nil:
		return nil, nil
	case site.Role == ir.FunctionResult:
		expr = f.Values.ResultAnnotations[site.Span]
	default:
		expr = f.Values.Values[site.Span]
	}
	switch expr.Op {
	case ir.ValueName:
		at := ir.SourceLocation{Path: site.Path, Span: site.Span}
		b := v.graph.Resolution.Names[at]
		if b.ValueSite.Path == site.Path && !f.Values.HasOperand(b.ValueSite.Span) {
			if sources := v.graph.ValueSources(at); len(sources) > 0 {
				return v.joinWrites(site.Path, sources, read)
			}
		}
		return v.bindingType(b, read), nil
	case ir.AliasValue:
		return read(ir.ExpressionKey{Path: site.Path, Span: expr.Input}), nil
	case ir.NamedType, ir.CallResult:
		return v.instance(f, expr, read)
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

// +spec=A unique callee supplies either a constructed class or the result
// of a function. Resolve its annotation in the defining file and scope.
// +link=component://docs/frontend/python.md#模块与导入
func (v *valueResolver) instance(f ir.Facts, expr ir.ValueExpr, read inference.ReadType) (ir.TypeSet, error) {
	space := ir.TypeSpace
	var targets []bindingTarget
	if expr.Op == ir.CallResult {
		space = ir.ValueSpace
		targets = v.graph.Resolution.Names[ir.SourceLocation{Path: f.Path, Span: expr.Input}].Targets
	} else {
		b, err := v.resolveName(f, expr.Name, expr.Qualifier, expr.Input, typeDeclarations)
		if err != nil {
			return nil, err
		}
		targets = b.Targets
	}
	if len(targets) == 0 && v.externalType(f, expr, space) {
		return ir.TypeSet{{Intrinsic: ir.External, Confidence: ir.Constrained}}, nil
	}
	if len(targets) != 1 || !targets[0].IsDeclaration() {
		return nil, nil
	}
	target := targets[0]
	file := v.files[target.Path]
	decl := file.Declarations[target.Declaration]
	if expr.Op == ir.CallResult && decl.Kind == "function" {
		if file.Values == nil || file.Values.ResultAnnotations[decl.NameSpan].Op != ir.NamedType {
			return nil, nil
		}
		result := read(ir.ResultKey(target.Path, decl.NameSpan))
		if len(result) != 1 {
			return nil, nil
		}
		t := result[0]
		t.Confidence = t.Confidence.Weaker(target.Confidence).Weaker(ir.Constrained)
		return ir.TypeSet{t}, nil
	}
	if decl.Kind != "class" {
		return nil, nil
	}
	t := ir.Type{Symbol: v.namespaces.SymbolOf(target.Ref).ID, Confidence: target.Confidence}
	if expr.Op == ir.CallResult {
		t.Confidence = t.Confidence.Weaker(ir.Constrained)
	}
	return ir.TypeSet{t}, nil
}

func wrappedBy(t ir.Type, layer ir.TypeLayer) bool {
	return len(t.Layers) > 0 && t.Layers[0] == layer
}
