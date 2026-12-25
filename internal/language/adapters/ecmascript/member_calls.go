package ecmascript

import (
	"context"

	"github.com/compforge/codegraph/internal/analysis/binding"
	"github.com/compforge/codegraph/internal/analysis/flow"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/internal/language/module"
	"github.com/compforge/codegraph/internal/pass"
)

// +spec=Keep the SDK selection for navigation. A replaced method cannot
// seed argument or result propagation before its value is known.
// +link=component://docs/analysis.md#属性中的函数值
func memberCalls(rules module.Rules) pass.Func {
	return func(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
		hasWrites := false
		for _, path := range paths {
			if v := g.Scope.Files[path].Values; v != nil && len(v.MemberWrites) > 0 {
				hasWrites = true
				break
			}
		}
		r := newResolver(ctx, g)
		if !hasWrites {
			if err := rules.Calls(ctx, g, paths, limit); err != nil {
				return err
			}
			return r.bindValues(paths, limit, true)
		}
		r.inputs = map[ir.SourceLocation][]ir.ArgumentBinding{}
		type pending struct {
			at     ir.SourceLocation
			site   *ir.CallSite
			proofs []ir.UseBinding
		}
		var members []pending
		direct := rules.DirectCalls(ctx, g)
		direct.Defer = func(call ir.CallOperand, lookup ir.CallLookup, site *ir.CallSite, proofs []ir.UseBinding) (bool, error) {
			at := call.Location()
			f := g.Scope.Files[at.Path]
			if f.Values == nil {
				return false, nil
			}
			if target, ok := ir.SingleCallee(proofs); ok {
				r.calls[at] = target
				if err := flow.VisitArguments(g, at, target, func(entry ir.SourceLocation, b ir.ArgumentBinding) error {
					r.inputs[entry] = append(r.inputs[entry], b)
					return nil
				}); err != nil {
					return false, err
				}
			}
			if call.Receiver != "" && (!call.Imported || lookup == ir.SelectedMember) && f.Values.Values[at.Span].Op == ir.CallResult {
				members = append(members, pending{at, site, proofs})
				return true, nil
			}
			return false, nil
		}
		if err := binding.ResolveCalls(ctx, g, paths, limit, direct); err != nil {
			return err
		}
		if err := r.indexWrites(paths); err != nil {
			return err
		}
		for _, m := range members {
			if err := ctx.Err(); err != nil {
				return err
			}
			path := m.at.Path
			v := g.Scope.Files[path].Values
			at := v.Values[m.at.Span].Input
			if r.changed(path, at) || r.staleResult(path, v.Values[at]) {
				m.site.Gap = "dynamic_call"
				continue
			}
			if err := g.BindCall(m.site, limit, m.proofs...); err != nil {
				return err
			}
		}
		return r.bindValues(paths, limit, true)
	}
}

// +spec=A leaf definition belongs to the object reached at that read.
// Validate every parent at its own read site, including an earlier copy.
// +link=component://docs/analysis.md#属性中的函数值
func (r *resolver) receiverChanged(path string, site Span) bool {
	parent := r.graph.Scope.Files[path].Values.MemberPaths[site].Receiver
	return parent.End != 0 && r.changed(path, parent)
}

func (r *resolver) changed(path string, site Span) bool {
	at := ir.SourceLocation{Path: path, Span: site}
	if changed, ok := r.changes[at]; ok {
		return changed
	}
	changed := r.memberChanged(path, site)
	r.changes[at] = changed
	return changed
}

func (r *resolver) memberChanged(path string, site Span) bool {
	v := r.graph.Scope.Files[path].Values
	expr := v.Values[site]
	if expr.Op != ir.MemberValue {
		return false
	}
	source := v.MemberPaths[site].Initializer
	sel := r.graph.Selections[ir.SourceLocation{Path: path, Span: expr.Selector}]
	if source.End != 0 && r.changed(path, source) {
		return true
	}
	if r.receiverChanged(path, site) && !(sel.ProjectedOperand && r.rebound(path, site)) {
		return true
	}
	members := sel.Members
	if len(members) == 1 && r.graph.Scope.Files[members[0].Path].Declarations[members[0].Declaration].Accessor != "" {
		return false
	}
	if v.Literals[v.MemberRoots[site]].Shape != nil && v.Literals[v.MemberRoots[site]].Fields[expr.Name].Value.End == 0 {
		return true
	}
	if r.replaced(operand{SourceLocation: ir.SourceLocation{Path: path, Span: site}}, expr) {
		return true
	}
	defs := r.definitions(ir.SourceLocation{Path: path, Span: site})
	return len(defs.Sites) > 0 && (len(defs.Sites) != 1 || defs.Sites[0] != v.MemberRoots[site])
}

// The signature selected for an original method does not establish
// the result of a different implementation stored in that slot.
func (r *resolver) staleResult(path string, expr ir.ValueExpr) bool {
	v := r.graph.Scope.Files[path].Values
	recv := v.Values[expr.Input]
	sel := r.graph.Selections[ir.SourceLocation{Path: path, Span: expr.Selector}]
	return !sel.ProjectedOperand && recv.Op == ir.CallResult && r.changed(path, recv.Input)
}
