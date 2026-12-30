package modulecall

import (
	"context"

	"github.com/compforge/codegraph/internal/compiler/analysis/binding"
	"github.com/compforge/codegraph/internal/compiler/analysis/flow"
	"github.com/compforge/codegraph/internal/ir"
)

// +spec=Keep the SDK selection for navigation. A replaced method cannot
// seed argument or result propagation before its value is known.
// +link=component://docs/compiler/analysis.md#属性中的函数值
func ResolveMutableMembers(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	hasWrites := false
	for _, path := range paths {
		if v := g.Scope.Files[path].Values; v != nil && len(v.MemberWrites) > 0 {
			hasWrites = true
			break
		}
	}
	if !hasWrites {
		if err := Resolve(ctx, g, paths, limit); err != nil {
			return err
		}
		return NewResolver(ctx, g).bindValues(paths, limit, true)
	}
	writes := NewWriteIndex(g, paths)
	writes.calls = make(map[ir.SourceLocation]ir.Ref)
	writes.inputs = make(map[ir.SourceLocation][]ir.ArgumentBinding)
	type pending struct {
		at     ir.SourceLocation
		site   *ir.CallSite
		proofs []ir.UseBinding
	}
	var members []pending
	direct := directCalls(ctx, g)
	direct.Defer = func(call ir.CallOperand, lookup ir.CallLookup, site *ir.CallSite, proofs []ir.UseBinding) (bool, error) {
		at := call.Location()
		f := g.Scope.Files[at.Path]
		if f.Values == nil {
			return false, nil
		}
		if target, ok := ir.SingleCallee(proofs); ok {
			writes.calls[at] = target
			if err := flow.VisitArguments(g, at, target, func(entry ir.SourceLocation, b ir.ArgumentBinding) error {
				writes.inputs[entry] = append(writes.inputs[entry], b)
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
	if err := writes.Analyze(ctx); err != nil {
		return err
	}
	defer writes.Release()
	r := writes.Resolver(ctx)
	for _, m := range members {
		if err := ctx.Err(); err != nil {
			return err
		}
		path := m.at.Path
		v := g.Scope.Files[path].Values
		at := v.Values[m.at.Span].Input
		if r.Changed(path, at) || r.staleResult(path, v.Values[at]) {
			g.RecordUnbound(m.site, ir.DynamicCallee)
			continue
		}
		if err := g.BindCall(m.site, limit, m.proofs...); err != nil {
			return err
		}
	}
	return r.bindValues(paths, limit, true)
}

// +spec=A leaf definition belongs to the object reached at that read.
// Validate every parent at its own read site, including an earlier copy.
// +link=component://docs/compiler/analysis.md#属性中的函数值
func (r *Resolver) receiverChanged(path string, site Span) bool {
	parent := r.graph.Scope.Files[path].Values.MemberPaths[site].Receiver
	return parent.End != 0 && r.Changed(path, parent)
}

func (r *Resolver) Changed(path string, site Span) bool {
	at := ir.SourceLocation{Path: path, Span: site}
	if changed, ok := r.changes[at]; ok {
		return changed
	}
	changed := r.memberChanged(path, site)
	r.changes[at] = changed
	return changed
}

func (r *Resolver) memberChanged(path string, site Span) bool {
	v := r.graph.Scope.Files[path].Values
	expr := v.Values[site]
	if expr.Op != ir.MemberValue {
		return false
	}
	source := v.MemberPaths[site].Initializer
	sel := r.graph.Selections[ir.SourceLocation{Path: path, Span: expr.Selector}]
	if source.End != 0 && r.Changed(path, source) {
		return true
	}
	if r.receiverChanged(path, site) && !(sel.ProjectedOperand && r.rebound(path, site)) {
		return true
	}
	members := sel.Members
	if len(members) == 1 && r.graph.Scope.Files[members[0].Path].Declarations[members[0].Declaration].Accessor != "" {
		return false
	}
	if r.graph.Resolution.Inputs.Modules.Objects[path].Order[v.MemberRoots[site]] != nil && v.Literals[v.MemberRoots[site]].Fields[expr.Name].Value.End == 0 {
		return true
	}
	if r.Replaced(ir.SourceLocation{Path: path, Span: site}, expr) {
		return true
	}
	defs := r.Definitions(ir.SourceLocation{Path: path, Span: site})
	return len(defs.Sites) > 0 && (len(defs.Sites) != 1 || defs.Sites[0] != v.MemberRoots[site])
}

// The signature selected for an original method does not establish
// the result of a different implementation stored in that slot.
func (r *Resolver) staleResult(path string, expr ir.ValueExpr) bool {
	v := r.graph.Scope.Files[path].Values
	recv := v.Values[expr.Input]
	sel := r.graph.Selections[ir.SourceLocation{Path: path, Span: expr.Selector}]
	return !sel.ProjectedOperand && recv.Op == ir.CallResult && r.Changed(path, recv.Input)
}
