package modulecall

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
)

func newCallableResolver(ctx context.Context, g *ir.Graph) callableResolver {
	return callableResolver{ctx: ctx, graph: g, cache: make(map[ir.SourceLocation][]ir.BindingTarget)}
}

// +spec=Resolve only classified calls after member selection. A copied
// method can supply a target without replacing the lexical callee.
// +link=component://docs/compiler/analysis.md#函数值绑定
func (r *callableResolver) callable(call ir.CallOperand) (ir.CallableBinding, error) {
	at := call.CalleeLocation()
	callee := call.Callee
	var targets []ir.BindingTarget
	var err error
	if call.CalleeExpression.End != 0 {
		// The last token of a computed callee represents only one operand.
		targets, err = r.operand(at)
	} else if direct := functions(r.graph, r.graph.Resolution.Names.At(at)); len(direct) > 0 {
		basis := "lexical_binding"
		if callee != nil && (callee.Basis == "imported_binding" || callee.Basis == "lexical_binding") {
			basis = callee.Basis
		} else if call.Imported {
			basis = "imported_binding"
		}
		return ir.CallableBinding{Targets: direct, Basis: basis}, nil
	} else {
		targets, err = r.copies(at)
	}
	return ir.CallableBinding{Targets: targets, Basis: "callable_binding"}, err
}

func functions(g *ir.Graph, b ir.NameBinding) []ir.BindingTarget {
	var targets []ir.BindingTarget
	for _, t := range b.Targets {
		if !t.IsDeclaration() {
			continue
		}
		d := g.Scope.Files[t.Path].Declarations[t.Declaration]
		if d.Kind == "function" || d.Callable {
			targets = append(targets, t)
		}
	}
	return targets
}

type callableResolver struct {
	ctx   context.Context
	graph *ir.Graph
	cache map[ir.SourceLocation][]ir.BindingTarget
}

// A copy reads its source at the assignment, before later writes. Only
// reaching definitions can authorize following mutable initializers.
func (r *callableResolver) copies(at ir.SourceLocation) ([]ir.BindingTarget, error) {
	decl := r.graph.Resolution.Names.At(at).ValueSite
	if v := r.graph.Scope.Files[at.Path].Values; v != nil && decl.Path == at.Path && v.CapturedWrites[decl.Span] {
		return nil, nil
	}
	sites := r.graph.ValueSources(at)
	if len(sites) == 0 {
		// An immutable alias may live outside this CFG, e.g. an exported constant.
		return r.operand(r.graph.Resolution.Names.At(at).ValueSite)
	}
	if len(sites) == 1 {
		return r.operand(ir.SourceLocation{Path: at.Path, Span: sites[0]})
	}
	// Every reaching assignment needs a target before the join can publish.
	var targets []ir.BindingTarget
	for _, site := range sites {
		next, err := r.operand(ir.SourceLocation{Path: at.Path, Span: site})
		if err != nil || len(next) == 0 {
			return nil, err
		}
		if err := r.graph.ChargeFlow(len(next)); err != nil {
			return nil, err
		}
		targets = append(targets, next...)
	}
	return r.graph.UniqueBindingTargets(targets), nil
}

func (r *callableResolver) operand(at ir.SourceLocation) ([]ir.BindingTarget, error) {
	if at.End <= at.Start {
		return nil, nil
	}
	if err := r.ctx.Err(); err != nil {
		return nil, err
	}
	if b, ok := r.cache[at]; ok {
		return b, nil
	}
	flow := r.graph.Scope.Files[at.Path].Values
	if flow == nil {
		return nil, nil
	}
	if err := r.graph.ChargeFlow(1); err != nil {
		return nil, err
	}
	// An unfinished entry cuts recursive copies. A cycle cannot prove
	// the complete set, even when another branch has a named target.
	r.cache[at] = nil
	expr := flow.Values[at.Span]
	var targets []ir.BindingTarget
	var err error
	switch expr.Op {
	case ir.FunctionType:
		if i, ok := flow.FunctionLiterals[at.Span]; ok {
			targets = []ir.BindingTarget{{Ref: ir.DeclarationRef(at.Path, i), Confidence: ir.Constrained}}
		}
	case ir.AliasValue:
		targets, err = r.operand(ir.SourceLocation{Path: at.Path, Span: expr.Input})
	case ir.ValueName, ir.MemberValue:
		// A namespace selector can be copied just like a named import.
		// Only the module binder supplies a name for a qualified operand.
		name := r.graph.Resolution.Names.At(at)
		if _, tracked := r.graph.Resolution.Inputs.Modules.Objects[at.Path]; expr.Op == ir.MemberValue && tracked && len(name.Targets) == 0 {
			// Member stores require the adapter's own complete source proof.
			return nil, nil
		}
		if len(name.Targets) <= 1 {
			targets = functions(r.graph, name)
			if len(targets) == 0 {
				targets, err = r.copies(at)
			} else {
				targets[0].Confidence = targets[0].Confidence.Weaker(ir.Constrained)
			}
		}
	}
	r.cache[at] = targets
	return targets, err
}
