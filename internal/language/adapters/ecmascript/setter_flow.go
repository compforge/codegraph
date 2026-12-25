package ecmascript

import (
	"slices"

	"github.com/compforge/codegraph/internal/analysis/flow"
	"github.com/compforge/codegraph/internal/ir"
)

type setterSlots struct {
	receiver, value int
	key             string
}

func (r *flowReader) recordSetter(name, site, rhs Span) {
	v := r.f.Values
	params := v.ParameterSites[name]
	s := setterSlots{receiver: slices.Index(params, v.MemberRoots[site]), value: slices.Index(params, v.Origins[rhs].Root), key: v.Values[site].Name}
	if s.receiver < 0 || s.value < 0 || s.key == "" {
		return
	}
	if r.syntax.setters == nil {
		r.syntax.setters = map[Span]setterSlots{}
	}
	r.syntax.setters[name] = s
}

// +spec=Only the exact application of a synchronous single-store function
// supplies a definite write. Preserve the receiver and value as evaluated
// in their own argument slots, including when the caller permutes them.
// +link=component://docs/analysis.md#成员值流
func setterStore(g *ir.Graph, path string, site Span, ref ir.Ref) (ir.FlowAccess, Span) {
	var none ir.FlowAccess
	if !ref.IsDeclaration() {
		return none, Span{}
	}
	owner := g.Scope.Files[ref.Path]
	if owner.Values == nil {
		return none, Span{}
	}
	s, ok := owner.Values.Syntax.(*valueSyntax)
	if !ok {
		return none, Span{}
	}
	name := owner.Declarations[ref.Declaration].NameSpan
	slots, ok := s.setters[name]
	if !ok || owner.Values.Reassigned[name] {
		return none, Span{}
	}
	b := ir.ArgumentBinding{Site: ir.SourceLocation{Path: path, Span: site}, Callee: ref, Slot: slots.receiver}
	f := g.Scope.Files[path]
	root := f.Values.Origins[b.Operand(g).Span].Root
	if root.End == 0 || f.Values.Values[root].Op != ir.ObjectValue {
		return none, Span{}
	}
	b.Slot = slots.value
	return ir.FlowAccess{Span: site, Variable: ir.FlowVariable{Receiver: root, Name: slots.key, Scope: f.Lexical.ScopeAt(root)}, Kind: ir.StoreName}, b.Operand(g).Span
}

// +spec=For a property invocation recover the supplied function only when
// the sole reaching store is the same application that modified this slot.
// +link=component://docs/analysis.md#成员值流
func (r *resolver) assignedByCall(at ir.SourceLocation, expr ir.ValueExpr) ir.SourceLocation {
	defs := r.definitions(at)
	if defs.MayBeUnbound || len(defs.Sites) != 1 {
		return ir.SourceLocation{}
	}
	site := ir.SourceLocation{Path: at.Path, Span: defs.Sites[0]}
	call, ok := r.calls[site]
	if !ok {
		return ir.SourceLocation{}
	}
	write, src := setterStore(r.graph, at.Path, site.Span, call)
	v := r.graph.Scope.Files[at.Path].Values
	root := ir.SourceLocation{Path: at.Path, Span: v.MemberRoots[at.Span]}
	if src.End == 0 || write.Variable.Receiver != root.Span || write.Variable.Name != expr.Name ||
		!r.before(site, at) || !v.Evaluations[site.Span].Direct || r.lastWrite[mutation{root, expr.Name}] != site {
		return ir.SourceLocation{}
	}
	if wild, ok := r.lastWrite[mutation{root, ""}]; ok && !r.before(wild, site) {
		return ir.SourceLocation{}
	}
	return ir.SourceLocation{Path: at.Path, Span: src}
}

func setterEffect(g *ir.Graph) flow.CallEffect {
	return func(path string, site Span) (ir.FlowAccess, bool, error) {
		v := g.Scope.Files[path].Values
		fn := v.Values[site].Input
		targets := g.Names[ir.SourceLocation{Path: path, Span: fn}].Targets
		if len(targets) != 1 || targets[0].Confidence != ir.Exact {
			return ir.FlowAccess{}, false, nil
		}
		write, input := setterStore(g, path, site, targets[0].Ref)
		return write, input.End != 0 && contains(v.Evaluations[site].Body, write.Variable.Receiver), nil
	}
}

// Effects in another body or through an ambiguous callable have no
// unique ordering at this read. Do not fall back to the initial field.
func (p *receiverFlow) indexSetters() error {
	if len(p.syntax.calls) == 0 {
		return nil
	}
	p.setters = map[Span]Span{}
	p.uncertain = map[ir.FlowVariable]bool{}
	for _, site := range p.syntax.calls {
		if err := p.ctx.Err(); err != nil {
			return err
		}
		if err := p.graph.ChargeFlow(1); err != nil {
			return err
		}
		fn := ir.SourceLocation{Path: p.path, Span: p.values.Values[site].Input}
		targets := p.graph.Names[fn].Targets
		if len(targets) == 1 && targets[0].Confidence == ir.Exact {
			write, input := setterStore(p.graph, p.path, site, targets[0].Ref)
			if input.End != 0 {
				if !p.syntax.optional[site] && contains(p.values.Evaluations[site].Body, write.Variable.Receiver) {
					p.setters[site] = input
				} else {
					p.uncertain[ir.FlowVariable{Receiver: write.Variable.Receiver, Name: write.Variable.Name}] = true
				}
				continue
			}
		}
		possible, err := p.callbacks.Resolve(operand{SourceLocation: fn})
		if err != nil {
			return err
		}
		for _, c := range possible {
			write, input := setterStore(p.graph, p.path, site, c.Target)
			if input.End != 0 {
				p.uncertain[ir.FlowVariable{Receiver: write.Variable.Receiver, Name: write.Variable.Name}] = true
			}
		}
	}
	return nil
}
