package ecmascript

import (
	"github.com/buke/typescript-go-internal/v7/pkg/ast"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/internal/language/adapters/ecmascript/tsprogram"
	"github.com/compforge/codegraph/pkg"
)

type arrayInput struct {
	site   Span
	spread bool
}

type arrayHistory struct {
	slot    ir.FlowVariable
	literal []arrayInput
	changes map[Span][]arrayInput
	escaped bool
}

// Empty, unannotated arrays can evolve as operands are inserted. A local
// alias observes the same history until either binding can be reassigned.
func (r *flowReader) recordArray(name Span, decl, initial *ast.Node) {
	if r.repeated || decl.Type() != nil || r.f.Values.Reassigned[name] {
		return
	}
	n := ast.SkipParentheses(initial)
	if alias := r.arrays[r.binding(n)]; alias != nil {
		r.arrays[name] = alias
	} else if ast.IsArrayLiteralExpression(n) && len(n.Elements()) == 0 {
		r.arrays[name] = &arrayHistory{slot: r.slot(r.span(n), ""), changes: map[Span][]arrayInput{}}
	}
}

func (r *flowReader) arrayInputs(nodes []*ast.Node) []arrayInput {
	var out []arrayInput
	for _, n := range nodes {
		if ast.IsOmittedExpression(n) {
			return nil
		}
		spread := ast.IsSpreadElement(n)
		if spread {
			n = n.Expression()
			if a := ast.SkipParentheses(n); ast.IsArrayLiteralExpression(a) && len(a.Elements()) == 0 {
				continue
			}
		}
		out = append(out, arrayInput{r.span(n), spread})
	}
	return out
}

func (r *flowReader) arrayCall(out []ir.FlowAction, n *ast.Node) []ir.FlowAction {
	fn := ast.SkipParentheses(n.Expression())
	for _, arg := range n.Arguments() {
		if a := r.arrays[r.binding(arg)]; a != nil {
			out = r.arrayChange(out, a, r.span(arg), nil)
		}
	}
	if !ast.IsAccessExpression(fn) {
		return out
	}
	a := r.arrays[r.binding(fn.Expression())]
	if a == nil {
		return out
	}
	var added []arrayInput
	_, key := tsprogram.MemberOperand(fn)
	if key != nil && !ast.IsOptionalChain(n) && (key.Text() == "push" || key.Text() == "unshift") {
		added = r.arrayInputs(n.Arguments())
		if len(added) == 0 {
			return out
		}
	}
	return r.arrayChange(out, a, r.span(n), added)
}

// +spec=An insertion depends on the previous contents, including loop
// back edges. An unknown mutation invalidates every subsequent snapshot.
// +link=component://docs/compiler/analysis.md#数组元素类型
func (r *flowReader) arrayChange(out []ir.FlowAction, a *arrayHistory, at Span, items []arrayInput) []ir.FlowAction {
	if !contains(r.body, a.slot.Receiver) {
		a.escaped = true
		return out
	}
	r.seed(a.slot)
	a.changes[at] = items
	return append(out, a.snapshot(at), ir.FlowAccess{Span: at, Variable: a.slot, Kind: ir.StoreName})
}

func (a *arrayHistory) snapshot(site Span) ir.FlowAccess {
	return ir.FlowAccess{Span: site, Variable: a.slot, Kind: ir.LoadName, Snapshot: true}
}

func (r *flowReader) arrayRead(out []ir.FlowAction, n *ast.Node) []ir.FlowAction {
	at := r.span(n)
	base := ast.SkipParentheses(n.Expression())
	a := r.arrays[r.binding(base)]
	switch {
	case a != nil:
		if !contains(r.body, a.slot.Receiver) {
			return out
		}
		r.seed(a.slot)
		out = append(out, a.snapshot(at))
	case ast.IsArrayLiteralExpression(base) && len(base.Elements()) > 1:
		// A spread may have the same static record shape as an earlier
		// literal. The SDK owns that common type and its declaration.
		for _, entry := range base.Elements() {
			if ast.IsSpreadElement(entry) {
				return out
			}
		}
		a = &arrayHistory{literal: r.arrayInputs(base.Elements())}
	case ast.IsConditionalExpression(base):
		branch := base.AsConditionalExpression()
		left, right := ast.SkipParentheses(branch.WhenTrue), ast.SkipParentheses(branch.WhenFalse)
		if !ast.IsArrayLiteralExpression(left) || !ast.IsArrayLiteralExpression(right) {
			return out
		}
		first, second := r.arrayInputs(left.Elements()), r.arrayInputs(right.Elements())
		if len(first) == 0 || len(second) == 0 {
			return out
		}
		a = &arrayHistory{literal: append(first, second...)}
	default:
		return out
	}
	if r.syntax.arrayReads == nil {
		r.syntax.arrayReads = map[Span]*arrayHistory{}
	}
	r.syntax.arrayReads[at] = a
	return out
}

func (p *receiverFlow) arrayElements(at Span, a *arrayHistory) ([]tsprogram.Projection, error) {
	if a.escaped {
		return nil, nil
	}
	items := a.literal
	if a.slot.Receiver.End != 0 {
		if err := p.prepare(); err != nil {
			return nil, err
		}
		queue := []Span{at}
		seen := map[Span]bool{at: true}
		for len(queue) > 0 {
			if err := p.ctx.Err(); err != nil {
				return nil, err
			}
			defs := p.graph.Index.Reaching[p.path].Snapshots[a.snapshot(queue[0])]
			queue = queue[1:]
			if err := p.graph.ChargeFlow(1 + len(defs.Sites)); err != nil {
				return nil, err
			}
			if defs.MayBeUnbound || len(defs.Sites) == 0 {
				return nil, nil
			}
			for _, site := range defs.Sites {
				if site == a.slot.Receiver || seen[site] {
					continue
				}
				added := a.changes[site]
				if len(added) == 0 {
					return nil, nil
				}
				if err := p.graph.ChargeFlow(len(added)); err != nil {
					return nil, err
				}
				seen[site] = true
				items = append(items, added...)
				queue = append(queue, site)
			}
		}
	}
	if err := p.graph.ChargeFlow(len(items)); err != nil {
		return nil, err
	}
	var out []tsprogram.Projection
	for _, arg := range items {
		out = append(out, tsprogram.Projection{Operand: pkg.Location{Path: p.path, StartByte: arg.site.Start, EndByte: arg.site.End}, ArrayElement: true, Spread: arg.spread})
	}
	return out, nil
}
