package ecmascript

import (
	"github.com/buke/typescript-go-internal/v7/pkg/ast"

	"github.com/compforge/codegraph/internal/frontend/ecmascript/tsprogram"
	"github.com/compforge/codegraph/internal/ir"
)

// A method and its arrows share one implicit receiver. Only a direct
// construction supplies a field object at entry. In particular a lazy
// initialization such as this.item ??= new Item() still needs the checker.
// +link=component://docs/frontend/typescript.md#其他接收者类型
type instanceFlow struct {
	owner  Span
	fields map[string]bool
	roots  map[string]Span
}

// A later reassignment or a write in a nested closure can invalidate a
// receiver identity even when its initializer is syntactically unique.
func (r *flowReader) indexWrites(n *ast.Node) bool {
	if ast.IsPropertyDeclaration(n) && !ast.HasStaticModifier(n) && n.Initializer() != nil && ast.IsNewExpression(ast.SkipParentheses(n.Initializer())) {
		if key, ok := ast.TryGetTextOfPropertyName(n.Name()); ok {
			if r.constructedFields == nil {
				r.constructedFields = map[*ast.Node]map[string]bool{}
			}
			if r.constructedFields[n.Parent] == nil {
				r.constructedFields[n.Parent] = map[string]bool{}
			}
			r.constructedFields[n.Parent][key] = true
		}
	}
	if (ast.IsVariableDeclaration(n) || ast.IsBindingElement(n)) && n.Name() != nil && ast.IsIdentifier(n.Name()) {
		decl := ast.GetRootDeclaration(n)
		if ast.IsVariableDeclaration(decl) && decl.Initializer() != nil && ast.IsNewExpression(ast.SkipParentheses(decl.Initializer())) {
			if r.constructedBindings == nil {
				r.constructedBindings = map[Span]bool{}
			}
			r.constructedBindings[r.span(n.Name())] = true
		}
	}
	if ast.IsBlock(n) && ast.IsTryStatement(n.Parent) && n.Parent.AsTryStatement().FinallyBlock == n {
		prior := r.inCleanup
		r.inCleanup = true
		defer func() { r.inCleanup = prior }()
	}
	if ast.IsCallExpression(n) && len(n.Arguments()) >= 2 && ast.IsIdentifier(n.Expression()) {
		for _, arg := range n.Arguments() {
			if site := r.binding(arg); site.End != 0 {
				r.passed[site] = true
			}
		}
	}
	if ast.IsIdentifier(n) && ast.IsAssignmentTarget(n) {
		if site := r.binding(n); site.End != 0 {
			v := r.f.Values
			if v.Reassigned == nil {
				v.Reassigned = map[Span]bool{}
			}
			v.Reassigned[site] = true
			if r.inCleanup {
				if r.cleanupBindings == nil {
					r.cleanupBindings = map[Span]bool{}
					r.syntax.cleanupStores = map[Span]bool{}
					r.syntax.cleanupChecks = map[Span]Span{}
				}
				r.cleanupBindings[site] = true
				r.syntax.cleanupStores[r.span(n)] = true
			}
			if fn := ast.GetContainingFunction(n); fn != nil && !contains(r.span(fn), site) {
				v.CapturedWrites[site] = true
			}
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
	if ast.IsOptionalChainRoot(n) {
		r.syntax.optional[expr.Selector] = true
	}
	r.f.Values.Values[r.span(n)] = expr
	if len(r.syntax.cleanupCopies) > 0 && ast.IsIdentifier(n.Expression()) && ast.IsCallExpression(n.Parent) && n.Parent.Expression() == n && directStatement(n.Parent) {
		r.syntax.postCleanupCalls[r.span(n)] = r.body
	}
	if memberWrite(n) {
		r.f.Values.MemberWrites[r.span(n)] = r.memberStore(ast.SkipParentheses(n.Expression()))
		if array := r.arrays[r.binding(n.Expression())]; array != nil {
			out = r.arrayChange(out, array, r.span(n), nil)
		}
	} else if ast.IsElementAccessExpression(n) && expr.Name == "" {
		out = r.arrayRead(out, n)
	}
	return out
}

func (r *flowReader) memberStore(recv *ast.Node) ir.MemberStore {
	if ast.IsPrototypeAccess(recv) {
		owner := ast.SkipParentheses(recv.Expression())
		if ast.IsPropertyAccessExpression(owner) {
			owner = owner.Name()
		}
		return ir.MemberStore{PrototypeOf: r.span(owner)}
	}
	if recv.Kind == ast.KindThisKeyword {
		fn := ast.GetThisContainer(recv, false, false)
		if ast.IsConstructorDeclaration(fn) && fn.Parent.Name() != nil {
			if i, ok := r.declarations[r.span(fn.Parent.Name())]; ok {
				return ir.MemberStore{ConstructedClass: ir.DeclarationRef(r.f.Path, i)}
			}
		}
	}
	return ir.MemberStore{}
}

// +spec=Copies of an object share its slots. A copied function reads the
// slot at the copy site. The entry definition represents the initial value,
// distinct from an unknown write on one incoming branch.
// +link=component://docs/compiler/analysis.md#属性中的函数值
func (r *flowReader) member(out []ir.FlowAction, site Span, kind ir.AccessKind) []ir.FlowAction {
	v := r.f.Values
	expr := v.Values[site]
	receiver := v.Origins[expr.Input]
	root := receiver.Root
	instance := r.instance != nil && root == r.instance.owner
	if instance && !r.instance.fields[expr.Name] {
		return out
	}
	// An incoming field can first appear inside an arrow. Its lifetime
	// belongs to the enclosing method even when its first use does not.
	owner := root
	if r.instance != nil && root.End != 0 && receiver.Read.End != 0 && r.instance.roots[v.Values[receiver.Read].Name] == root {
		owner = r.instance.owner
	}
	local := owner.End != 0 && contains(r.body, owner)
	path := ir.MemberPath{Receiver: receiver.Read}
	if kind != ir.StoreName {
		// Keep the object observed by an earlier alias. A subsequent
		// straight-line RHS is a candidate until the CFG confirms it.
		field := v.Origins[v.Literals[root].Fields[expr.Name].Value]
		// +spec=Each method starts with its own instance field values.
		// An arrow captures those slots. A later store replaces only the
		// selected slot, leaving earlier copies on their original object.
		// +link=component://docs/compiler/analysis.md#属性中的函数值
		if instance {
			if r.instance.roots[expr.Name].End == 0 {
				r.instance.roots[expr.Name] = expr.Selector
			}
			field.Root = r.instance.roots[expr.Name]
		}
		stable := !r.keys[expr.Name]
		if !stable && local && !r.repeated {
			store := r.slots[r.slot(root, expr.Name)]
			stable = store.End == 0 || v.Evaluations[store].Direct
			if stable && store.End != 0 {
				path.Store = store
				field = v.Origins[v.WriteSources[store]]
			}
		}
		if field.Root.End != 0 || field.Read.End != 0 || receiver.Read.End != 0 {
			value := ir.ObjectOrigin{Read: site}
			if stable {
				value.Root, path.Initializer = field.Root, field.Read
			}
			v.Origins[site] = value
		}
	}
	if path != (ir.MemberPath{}) {
		v.MemberPaths[site] = path
	}
	if root.End == 0 || expr.Name == "" || kind == ir.StoreName && !local {
		return out
	}
	v.MemberRoots[site] = root
	if !local {
		if r.keys[expr.Name] || r.passed[root] {
			r.capture(owner, ir.FlowAccess{Variable: r.slot(root, expr.Name), Span: site, Kind: ir.LoadName})
		}
		return out
	}
	// A loop can revisit a read after a setter, and another invocation
	// can receive the same object. A fresh local copied before a loop
	// still precedes all call effects inside it.
	if kind == ir.LoadName && !r.repeated && !r.parameters[root] {
		r.evaluated(site, ir.Evaluation{})
	}
	if !r.keys[expr.Name] && !r.passed[root] {
		return out
	}
	slot := r.slot(root, expr.Name)
	r.seed(slot)
	if kind == ir.StoreName {
		if r.slots[slot].End == 0 {
			r.written[root] = append(r.written[root], expr.Name)
		}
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
	if r.syntax.scopes == nil {
		r.syntax.scopes = map[Span]int{}
	}
	scope, ok := r.syntax.scopes[root]
	if !ok {
		scope = r.f.Lexical.ScopeAt(root)
		r.syntax.scopes[root] = scope
	}
	return ir.FlowVariable{Receiver: root, Name: name, Scope: scope}
}

func (r *flowReader) destructure(out []ir.FlowAction, pattern *ast.Node, input Span) []ir.FlowAction {
	v := r.f.Values
	excluded := map[string]bool{}
	for _, item := range pattern.Elements() {
		// Rest allocates a distinct object. The checker owns its initial
		// shape, while subsequent stores affect only this binding.
		if item.AsBindingElement().DotDotDotToken != nil && ast.IsIdentifier(item.Name()) {
			name := r.span(item.Name())
			v.Origins[name] = ir.ObjectOrigin{Root: name}
			if excluded != nil {
				for _, key := range r.written[v.Origins[input].Root] {
					if excluded[key] {
						continue
					}
					if r.syntax.rest == nil {
						r.syntax.rest = map[Span]Span{}
					}
					r.syntax.rest[name] = input
					out = append(out, ir.FlowAccess{Variable: r.slot(v.Origins[input].Root, key), Span: name, Kind: ir.LoadName, Snapshot: true})
				}
			}
			out = r.access(out, item.Name(), ir.StoreName)
			continue
		}
		_, key := tsprogram.MemberOperand(item)
		if key == nil {
			excluded = nil
		} else if excluded != nil {
			excluded[key.Text()] = true
		}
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
			// +spec=A const binding holds the member read at destructuring.
			// Capturing it does not read the original property again.
			// +link=component://docs/frontend/typescript.md#局部值的来源
			if ast.IsVarConst(ast.GetRootDeclaration(item)) {
				if r.destructuredConsts == nil {
					r.destructuredConsts = map[Span]bool{}
				}
				r.destructuredConsts[site] = true
			}
			if site != at {
				r.write(site, at)
				v.CopyOrigin(site, at)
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
	if direct && r.parameters[v.MemberRoots[site]] && r.parameters[v.Origins[r.span(right)].Root] && soleStatement(n) {
		v.MemberWrites[site] = ir.MemberStore{Setter: true}
		if ast.IsIdentifier(left.Expression()) && ast.IsIdentifier(right) {
			fn := n.Parent.Parent.Parent
			name := r.bodies[fn]
			if name.End != 0 {
				r.recordSetter(name, site, r.span(right))
			}
		}
	}
}

func (r *flowReader) forwarder(call *ast.Node) bool {
	if !soleStatement(call) {
		return false
	}
	for _, arg := range call.Arguments() {
		if !ast.IsIdentifier(arg) || !r.parameters[r.f.Values.Origins[r.span(arg)].Root] {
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
