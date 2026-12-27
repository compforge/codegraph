package modulecall

import "github.com/compforge/codegraph/internal/compiler/ir"

// +spec=Only the exact application of a synchronous single-store function
// supplies a definite write. Preserve the receiver and value as evaluated
// in their own argument slots, including when the caller permutes them.
// +link=component://docs/compiler/analysis.md#成员值流
func SetterStore(g *ir.Graph, path string, site Span, ref ir.Ref) (ir.FlowVariable, Span) {
	var none ir.FlowVariable
	if !ref.IsDeclaration() {
		return none, Span{}
	}
	owner := g.Scope.Files[ref.Path]
	if owner.Values == nil {
		return none, Span{}
	}
	name := owner.Declarations[ref.Declaration].NameSpan
	slots, ok := g.CallInputs.Modules.Objects[ref.Path].Setters[name]
	if !ok || owner.Values.Reassigned[name] {
		return none, Span{}
	}
	b := ir.ArgumentBinding{Site: ir.SourceLocation{Path: path, Span: site}, Callee: ref, Slot: slots.Receiver}
	f := g.Scope.Files[path]
	root := f.Values.Origins[b.Operand(g).Span].Root
	if root.End == 0 || f.Values.Values[root].Op != ir.ObjectValue {
		return none, Span{}
	}
	b.Slot = slots.Value
	return ir.FlowVariable{Receiver: root, Name: slots.Key}, b.Operand(g).Span
}

// +spec=For a property invocation recover the supplied function only when
// the sole reaching store is the same application that modified this slot.
// +link=component://docs/compiler/analysis.md#成员值流
func (r *Resolver) assignedByCall(at ir.SourceLocation, expr ir.ValueExpr) ir.SourceLocation {
	defs := r.Definitions(at)
	if defs.MayBeUnbound || len(defs.Sites) != 1 {
		return ir.SourceLocation{}
	}
	site := ir.SourceLocation{Path: at.Path, Span: defs.Sites[0]}
	call, ok := r.calls[site]
	if !ok {
		return ir.SourceLocation{}
	}
	write, src := SetterStore(r.graph, at.Path, site.Span, call)
	v := r.graph.Scope.Files[at.Path].Values
	root := ir.SourceLocation{Path: at.Path, Span: v.MemberRoots[at.Span]}
	if src.End == 0 || write.Receiver != root.Span || write.Name != expr.Name ||
		!r.before(site, at) || !v.Evaluations[site.Span].Direct || r.lastWrite[mutation{root, expr.Name}] != site {
		return ir.SourceLocation{}
	}
	if wild, ok := r.lastWrite[mutation{root, ""}]; ok && !r.before(wild, site) {
		return ir.SourceLocation{}
	}
	return ir.SourceLocation{Path: at.Path, Span: src}
}
