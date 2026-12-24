package ecmascript

import (
	"github.com/buke/typescript-go-internal/v7/pkg/ast"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/internal/language/adapters/ecmascript/tsprogram"
)

// A later reassignment or a write in a nested closure can invalidate a
// receiver identity even when its initializer is syntactically unique.
func (r *flowReader) indexWrites(n *ast.Node) bool {
	if ast.IsIdentifier(n) && ast.IsAssignmentTarget(n) {
		site := r.binding(n)
		r.reassigned[site] = true
		if fn := ast.GetContainingFunction(n); fn != nil && site.End != 0 && !contains(r.span(fn), site) {
			r.f.Values.CapturedWrites[site] = true
		}
	}
	if (ast.IsPropertyAccessExpression(n) || ast.IsElementAccessExpression(n)) && memberWrite(n) {
		if _, name := tsprogram.MemberOperand(n); name != nil {
			r.keys[name.Text()] = true
		}
	}
	return n.ForEachChild(r.indexWrites)
}

func contains(scope, site Span) bool { return scope.Start <= site.Start && site.End <= scope.End }

func memberWrite(n *ast.Node) bool {
	return ast.IsAssignmentTarget(n) || ast.IsDeleteExpression(n.Parent)
}

func (r *flowReader) write(site, input Span) {
	v := r.f.Values
	v.RecordWrite(site, input, v.Values[input])
}

// The receiver is evaluated before the RHS, the slot is replaced after it.
func (r *flowReader) receiver(out []ir.FlowAction, n *ast.Node) []ir.FlowAction {
	out = r.actions(out, n.Expression())
	expr := ir.ValueExpr{Op: ir.MemberValue, Input: r.span(n.Expression())}
	if _, name := tsprogram.MemberOperand(n); name != nil {
		expr.Name, expr.Selector = name.Text(), r.span(name)
	} else if ast.IsElementAccessExpression(n) {
		out = r.actions(out, n.AsElementAccessExpression().ArgumentExpression)
	}
	r.f.Values.Values[r.span(n)] = expr
	return out
}

// +spec=Copies of an object share its slots. A copied function reads the
// slot at the copy site. The entry definition represents the initial value,
// distinct from an unknown write on one incoming branch.
// +link=component://docs/analysis.md#属性中的函数值
func (r *flowReader) member(out []ir.FlowAction, site Span, kind ir.AccessKind) []ir.FlowAction {
	v := r.f.Values
	expr := v.Values[site]
	receiver := r.origins[expr.Input]
	root := receiver.Root
	local := root.End != 0 && contains(r.body, root)
	path := ir.MemberPath{Receiver: receiver.Read}
	if kind == ir.StoreName {
		v.MemberWrites[site] = ir.MemberStore{}
	} else {
		// Keep the object observed by an earlier alias. A subsequent
		// straight-line RHS is a candidate until the CFG confirms it.
		field := r.origins[v.Literals[root].Fields[expr.Name].Value]
		stable := !r.keys[expr.Name]
		if !stable && local && !r.uncertain {
			store := r.slots[r.slot(root, expr.Name)]
			stable = store.End == 0 || v.Evaluations[store].Direct
			if stable && store.End != 0 {
				path.Store = store
				field = r.origins[v.WriteSources[store]]
			}
		}
		if field.Root.End != 0 || field.Read.End != 0 || receiver.Read.End != 0 {
			value := ir.ObjectOrigin{Read: site}
			if stable {
				value.Root, path.Initializer = field.Root, field.Read
			}
			r.origins[site] = value
		}
	}
	if path != (ir.MemberPath{}) {
		v.MemberPaths[site] = path
	}
	if root.End == 0 || expr.Name == "" || kind == ir.StoreName && (!local || r.uncertain) {
		return out
	}
	v.MemberRoots[site] = root
	if !local {
		return out
	}
	// A loop can revisit a read after a setter, and another invocation
	// can receive the same object. A fresh local copied before a loop
	// still precedes all call effects inside it.
	if kind == ir.LoadName && !r.uncertain && !r.parameters[root] {
		r.evaluated(site, ir.Evaluation{})
	}
	if !r.keys[expr.Name] {
		return out
	}
	slot := r.slot(root, expr.Name)
	if _, seeded := r.slots[slot]; !seeded {
		r.slots[slot] = Span{}
		r.seeds = append(r.seeds, ir.FlowAccess{Variable: slot, Span: root, Kind: ir.StoreName})
	}
	if kind == ir.StoreName {
		r.slots[slot] = site
		if path.Receiver.End != 0 {
			// Preserve the preceding definition if a parent replacement
			// later proves that this store went to a different allocation.
			out = append(out, ir.FlowAccess{Variable: slot, Span: site, Kind: ir.LoadName})
		}
	}
	return append(out, ir.FlowAccess{Variable: slot, Span: site, Kind: kind})
}

func (r *flowReader) slot(root Span, name string) ir.FlowVariable {
	return ir.FlowVariable{Receiver: root, Name: name, Scope: r.f.Lexical.ScopeAt(root)}
}

func (r *flowReader) destructure(out []ir.FlowAction, pattern *ast.Node, input Span) []ir.FlowAction {
	v := r.f.Values
	for _, item := range pattern.Elements() {
		_, key := tsprogram.MemberOperand(item)
		if key == nil || item.Initializer() != nil {
			// A default expression can execute its own stores, but only
			// on the path where the selected property is undefined.
			out = append(out, &ir.FlowBranch{Condition: &ir.BranchCondition{Site: r.span(item)}, Yes: r.actions(nil, item)})
			continue
		}
		at := r.span(item)
		v.Values[at] = ir.ValueExpr{Op: ir.MemberValue, Input: input, Name: key.Text(), Selector: r.span(key)}
		out = r.member(out, at, ir.LoadName)
		name := item.Name()
		if ast.IsObjectBindingPattern(name) {
			out = r.destructure(out, name, at)
		} else if ast.IsIdentifier(name) {
			site := r.span(name)
			if site != at {
				r.write(site, at)
				r.origins[site] = r.origins[at]
			}
			out = r.access(out, name, ir.StoreName)
		}
	}
	return out
}

func directStatement(n *ast.Node) bool {
	return ast.IsExpressionStatement(n.Parent) && ast.IsFunctionOrModuleBlock(n.Parent.Parent)
}

// Only an unconditional assignment between simple parameters in a
// synchronous function can disconnect a previous receiver at the caller.
func (r *flowReader) recordAssignment(n, left, right *ast.Node) {
	site := r.span(left)
	v := r.f.Values
	direct := directStatement(n)
	r.evaluated(site, ir.Evaluation{Direct: direct})
	if direct && r.parameters[v.MemberRoots[site]] && r.parameters[r.origins[r.span(right)].Root] && soleStatement(n) {
		v.MemberWrites[site] = ir.MemberStore{Setter: true}
	}
}

func (r *flowReader) forwarder(call *ast.Node) bool {
	if !soleStatement(call) {
		return false
	}
	for _, arg := range call.Arguments() {
		if !ast.IsIdentifier(arg) || !r.parameters[r.origins[r.span(arg)].Root] {
			return false
		}
	}
	return true
}

// The caller has already checked that n is a direct expression statement.
func soleStatement(n *ast.Node) bool {
	body := n.Parent.Parent
	fn := body.Parent
	if !ast.IsBlock(body) || !ast.IsFunctionDeclaration(fn) || len(body.Statements()) != 1 ||
		ast.IsAsyncFunction(fn) || fn.BodyData().AsteriskToken != nil {
		return false
	}
	for _, p := range fn.Parameters() {
		if !ast.IsIdentifier(p.Name()) || p.Initializer() != nil || p.AsParameterDeclaration().DotDotDotToken != nil {
			return false
		}
	}
	return true
}
