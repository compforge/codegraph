package ecmascript

import (
	"github.com/buke/typescript-go-internal/v7/pkg/ast"

	"github.com/compforge/codegraph/internal/ir"
)

// Keep the SDK tree local to extraction. Scope lookup distinguishes two
// bindings with the same spelling before their loads enter the shared CFG.
type flowReader struct {
	constructedFields   map[*ast.Node]map[string]bool
	instance            *instanceFlow
	constructedBindings map[Span]bool
	destructuredConsts  map[Span]bool
	unreadInstances     map[Span]bool
	arrays              map[Span]*arrayHistory
	cleanupBindings     map[Span]bool
	inCleanup           bool
	returnCount         int
	hasCleanup          bool
	*Dialect
	parameters map[Span]bool
	keys       map[string]bool
	body       Span
	seeds      []ir.FlowAction
	slots      map[ir.FlowVariable]Span
	repeated   bool
	parent     *flowReader
	deferred   bool
	captures   []ir.FlowAction
	syntax     *valueSyntax
	written    map[Span][]string
	passed     map[Span]bool
}

func (d *Dialect) projectFlow() {
	v := d.f.Values
	v.MemberWrites = map[Span]ir.MemberStore{}
	v.Origins = map[Span]ir.ObjectOrigin{}
	v.MemberRoots = map[Span]Span{}
	v.MemberPaths = map[Span]ir.MemberPath{}
	v.Evaluations = map[Span]ir.Evaluation{}
	v.CapturedWrites = map[Span]bool{}
	syntax := &valueSyntax{language: d.f.Language, captures: map[Span]bool{}, annotated: map[Span]bool{}}
	syntax.nullish, syntax.optional = map[Span]bool{}, map[Span]bool{}
	v.Syntax = syntax
	r := flowReader{Dialect: d, syntax: syntax, written: map[Span][]string{},
		parameters: map[Span]bool{}, keys: map[string]bool{}, passed: map[Span]bool{},
		slots: map[ir.FlowVariable]Span{}, body: d.span(d.file.AsNode())}
	r.arrays = map[Span]*arrayHistory{}
	r.indexWrites(d.file.AsNode())
	// +spec=A constructed receiver, including one obtained by destructuring,
	// needs a selection or a concrete callable. A method with the same
	// spelling in an unrelated local class supplies neither.
	// +link=component://docs/frontend/typescript.md#编译器提供的接收者类型
	if len(r.constructedBindings) > 0 {
		for i := range d.f.Calls {
			call := &d.f.Calls[i]
			if call.Blocked || call.Receiver == "" || len(call.Targets) > 0 {
				continue
			}
			visible := d.f.Lexical.LookupIn(call.Receiver, call.NameSpan, ir.ValueSpace)
			if len(visible) == 1 && len(visible[0].Hints) == 0 && r.constructedBindings[visible[0].NameSite] {
				call.Targets = []ir.CallTarget{{Kind: "method", Name: call.Name, Basis: "receiver_binding"}}
			}
		}
	}
	d.f.StructuredFlow = ir.StructuredFlow{{}}
	actions := r.actions(nil, d.file.AsNode())
	d.f.StructuredFlow[0].Actions = append(r.seeds, actions...)
	syntax.bodyCount = len(d.f.StructuredFlow)
	for i, decl := range d.f.Declarations {
		if decl.Kind == "variable" && v.Reassigned[decl.NameSpan] {
			d.f.Declarations[i].Callable = false
		}
	}
}

func (r *flowReader) access(out []ir.FlowAction, n *ast.Node, kind ir.AccessKind) []ir.FlowAction {
	at := r.span(n)
	if variable, ok := r.f.Lexical.FlowVariable(n.Text(), at); ok {
		a := ir.FlowAccess{Variable: variable, Span: at, Kind: kind}
		if kind == ir.LoadName {
			decl := r.binding(n)
			if decl.End != 0 && !contains(r.body, decl) && !r.parameters[decl] &&
				!r.destructuredConsts[decl] && r.f.Values.Values[decl].Op != ir.AliasValue {
				r.capture(decl, a)
				return out
			}
		}
		return append(out, a)
	}
	return out
}

func (r *flowReader) binding(n *ast.Node) Span {
	n = ast.SkipOuterExpressions(n, ast.OEKAll)
	if ast.IsIdentifier(n) {
		if bs := r.f.Lexical.Lookup(n.Text(), r.span(n)); len(bs) == 1 {
			return bs[0].NameSite
		}
	}
	return Span{}
}

// +spec=The TypeScript this parameter occupies no runtime argument slot.
// Unmodeled binding patterns still consume one. A rest value is an array.
func (r *flowReader) function(n *ast.Node) []ir.FlowAction {
	nested := *r
	nested.parent, nested.captures = r, nil
	nested.deferred = ast.IsFunctionExpressionOrArrowFunction(n)
	r = &nested
	r.returnCount, r.hasCleanup = 0, false
	r.body, r.seeds, r.slots, r.repeated = r.span(n), nil, map[ir.FlowVariable]Span{}, false
	if !ast.IsArrowFunction(n) {
		r.instance = nil
		if fields := r.constructedFields[n.Parent]; len(fields) != 0 && !ast.HasStaticModifier(n) {
			r.instance = &instanceFlow{owner: r.body, fields: fields, roots: map[string]Span{}}
		}
	}
	body := ir.FlowBody{ResultOwner: -1, ResultSite: r.bodies[n], DeclaredResult: n.Type() != nil, Async: ast.IsAsyncFunction(n)}
	if n.BodyData().AsteriskToken != nil {
		body.ResultSite = Span{}
	}
	var params []Span
	for _, p := range n.Parameters() {
		if x := p.Initializer(); x != nil {
			body.Actions = r.actions(body.Actions, x)
		}
		if ast.IsThisParameter(p) {
			continue
		}
		var entry Span
		if ast.IsIdentifier(p.Name()) && p.AsParameterDeclaration().DotDotDotToken == nil {
			entry = r.span(p.Name())
			if p.Type() != nil {
				r.syntax.annotated[entry] = true
			}
			r.f.Values.Origins[entry] = ir.ObjectOrigin{Root: entry}
			r.parameters[entry] = true
			body.Actions = r.access(body.Actions, p.Name(), ir.StoreName)
		}
		params = append(params, entry)
	}
	if body.ResultSite.End != 0 {
		if owner, ok := r.declarations[body.ResultSite]; ok {
			body.ResultOwner = owner
		}
		r.f.Values.ParameterSites[body.ResultSite] = params
		if !body.Async && len(params) == 1 && ast.IsFunctionDeclaration(n) && len(n.TypeParameters()) == 1 {
			if r.syntax.genericResults == nil {
				r.syntax.genericResults = map[Span]bool{}
			}
			r.syntax.genericResults[body.ResultSite] = true
		}
	}
	body.Actions = r.actions(body.Actions, n.Body())
	if body.ResultSite.End != 0 && !body.Async && !body.DeclaredResult && r.returnCount == 1 && !r.hasCleanup && ast.IsFunctionDeclaration(n) && len(n.TypeParameters()) == 0 {
		if jump, ok := body.Actions[len(body.Actions)-1].(ir.FlowJump); ok && jump.Kind == ir.Return && r.f.Values.Literals[jump.Result].Shape != nil {
			if r.syntax.literalFactories == nil {
				r.syntax.literalFactories = map[Span]bool{}
			}
			r.syntax.literalFactories[body.ResultSite] = true
		}
	}
	// An inline argument can belong to the enclosing declaration. Retain
	// its own exits under its expression span without publishing a symbol.
	if r.deferred && !body.Async && !body.DeclaredResult && n.BodyData().AsteriskToken == nil && (r.returnCount > 1 || r.hasCleanup) && ast.IsCallExpression(n.Parent) && len(n.Parent.TypeArguments()) == 0 {
		if body.ResultSite.End == 0 {
			body.ResultSite = r.span(n)
		}
		if r.syntax.callbackBodies == nil {
			r.syntax.callbackBodies = map[Span]int{}
		}
		r.syntax.callbackBodies[r.span(n)] = body.ResultOwner
	}
	if !ast.IsBlock(n.Body()) {
		body.Actions = append(body.Actions, ir.FlowJump{Kind: ir.Return, Result: r.span(n.Body())})
	}
	if body.ResultSite.End != 0 && !body.DeclaredResult && !body.Async && len(params) == 0 && ast.IsFunctionDeclaration(n) && (r.returnCount > 1 || r.hasCleanup) {
		if r.syntax.complexReturns == nil {
			r.syntax.complexReturns = map[Span]bool{}
		}
		r.syntax.complexReturns[body.ResultSite] = true
	}
	body.Actions = append(r.seeds, body.Actions...)
	if body.ResultSite.End != 0 && len(body.Actions) != 0 {
		if jump, ok := body.Actions[len(body.Actions)-1].(ir.FlowJump); ok && jump.Kind == ir.Return {
			if r.syntax.terminalReturns == nil {
				r.syntax.terminalReturns = make(map[Span]Span)
			}
			r.syntax.terminalReturns[body.ResultSite] = jump.Result
		}
	}
	r.f.StructuredFlow = append(r.f.StructuredFlow, body)
	return r.captures
}

// +spec=Arithmetic and bitwise operations consume a value without
// forwarding its identity. A logical expression can forward either operand.
// +link=component://docs/compiler/pipeline.md#分析目标与执行计划
func (r *flowReader) localScalar(n *ast.Node, binding Span) bool {
	if binding.End == 0 || !ast.IsBinaryExpression(n.Parent) {
		return false
	}
	kind := n.Parent.AsBinaryExpression().OperatorToken.Kind
	if !ast.IsShiftOperatorOrHigher(kind) && !ast.IsBitwiseOperator(kind) {
		return false
	}
	i, ok := r.declarations[binding]
	if !ok {
		return false
	}
	d := r.f.Declarations[i]
	if d.Parent < 0 || (d.Kind != "variable" && d.Kind != "constant") {
		return false
	}
	owner := r.f.Declarations[d.Parent]
	// The declaration span may exclude export modifiers.
	return owner.IsCallable() && owner.End == r.body.End && contains(r.body, owner.Span)
}

func (r *flowReader) actions(out []ir.FlowAction, n *ast.Node) []ir.FlowAction {
	if n == nil || ast.IsTypeNode(n) || ast.IsImportDeclaration(n) || ast.IsExportDeclaration(n) {
		return out
	}
	if ast.IsFunctionLikeDeclaration(n) {
		if n.Body() != nil {
			return append(out, r.function(n)...)
		}
		return out
	}
	v := r.f.Values
	switch n.Kind {
	case ast.KindThisKeyword:
		if r.instance != nil {
			v.Origins[r.span(n)] = ir.ObjectOrigin{Root: r.instance.owner}
		}
		return out
	case ast.KindIfStatement:
		s := n.AsIfStatement()
		return append(out, &ir.FlowBranch{
			Condition: &ir.BranchCondition{Site: r.span(s.Expression), Actions: r.actions(nil, s.Expression)},
			Yes:       r.actions(nil, s.ThenStatement),
			No:        r.actions(nil, s.ElseStatement),
		})
	case ast.KindTryStatement:
		s := n.AsTryStatement()
		r.hasCleanup = r.hasCleanup || s.FinallyBlock != nil
		a := &ir.FlowTry{Body: r.actions(nil, s.TryBlock)}
		if s.CatchClause != nil {
			a.Handlers = []ir.FlowHandler{{CatchAll: true, Body: r.actions(nil, s.CatchClause)}}
		}
		a.Finally = r.actions(nil, s.FinallyBlock)
		return append(out, a)
	case ast.KindReturnStatement, ast.KindThrowStatement:
		jump := ir.FlowJump{Kind: ir.Throw}
		if ast.IsReturnStatement(n) {
			jump.Kind = ir.Return
			r.returnCount++
			if x := n.Expression(); x != nil && x.Kind != ast.KindNullKeyword {
				jump.Result = r.span(x)
			}
		}
		return append(r.actions(out, n.Expression()), jump)
	case ast.KindForOfStatement, ast.KindForInStatement, ast.KindForStatement, ast.KindDoStatement, ast.KindWhileStatement:
		return r.loop(out, n)
	case ast.KindBreakStatement, ast.KindContinueStatement:
		if ast.IsBreakStatement(n) && n.AsBreakStatement().Label != nil || ast.IsContinueStatement(n) && n.AsContinueStatement().Label != nil {
			return append(out, ir.FlowInvalidation{MayJump: true, Barrier: ir.InvalidateAll})
		}
		if ast.IsBreakStatement(n) {
			return append(out, ir.FlowJump{Kind: ir.Break})
		}
		return append(out, ir.FlowJump{Kind: ir.Continue})
	case ast.KindSwitchStatement:
		return r.selection(out, n.AsSwitchStatement())
	case ast.KindBinaryExpression:
		b := n.AsBinaryExpression()
		switch b.OperatorToken.Kind {
		case ast.KindAmpersandAmpersandToken, ast.KindBarBarToken, ast.KindQuestionQuestionToken:
			if b.OperatorToken.Kind == ast.KindQuestionQuestionToken && ast.IsAccessExpression(b.Left) {
				if r.syntax.fallback == nil {
					r.syntax.fallback = map[Span][2]Span{}
				}
				r.syntax.fallback[r.span(n)] = [2]Span{r.span(b.Left), r.span(b.Right)}
			}
			return append(out, &ir.FlowBranch{Condition: &ir.BranchCondition{Site: r.span(b.Left), Actions: r.actions(nil, b.Left)}, Yes: r.actions(nil, b.Right)})
		case ast.KindQuestionQuestionEqualsToken:
			left := ast.SkipParentheses(b.Left)
			if ast.IsIdentifier(left) {
				site := r.span(left)
				branch := &ir.FlowBranch{Condition: &ir.BranchCondition{Site: site, Actions: r.access(nil, left, ir.LoadName)}}
				branch.Yes = r.access(r.actions(nil, b.Right), left, ir.StoreName)
				r.write(site, r.span(b.Right))
				if r.syntax.coalescing == nil {
					r.syntax.coalescing = map[Span]bool{}
				}
				r.syntax.coalescing[site] = true
				out = append(out, branch)
				if variable, ok := r.f.Lexical.FlowVariable(left.Text(), site); ok {
					v.Values[r.span(n)] = ir.ValueExpr{Op: ir.ValueName, Name: left.Text()}
					out = append(out, ir.FlowAccess{Variable: variable, Span: r.span(n), Kind: ir.LoadName})
				}
				return out
			}
		case ast.KindEqualsToken:
			left := ast.SkipOuterExpressions(b.Left, ast.OEKAll)
			if ast.IsIdentifier(left) {
				out = r.actions(out, b.Right)
				r.write(r.span(left), r.span(b.Right))
				if site := r.binding(left); site.End != 0 && contains(r.body, site) {
					if directStatement(n) && !r.repeated && !v.CapturedWrites[site] {
						v.CopyOrigin(site, r.span(b.Right))
					} else {
						delete(v.Origins, site)
					}
				}
				return r.access(out, left, ir.StoreName)
			}
			if ast.IsPropertyAccessExpression(left) || ast.IsElementAccessExpression(left) {
				out = r.receiver(out, left)
				out = r.actions(out, b.Right)
				r.write(r.span(left), r.span(b.Right))
				out = r.member(out, r.span(left), ir.StoreName)
				r.recordAssignment(n, left, b.Right)
				return out
			}
		}
	case ast.KindPropertyDeclaration:
		if ast.IsIdentifier(n.Name()) && stableFieldInitializer(n) && ast.IsIdentifier(n.Initializer()) {
			out = r.actions(out, n.Initializer())
			r.write(r.span(n.Name()), r.span(n.Initializer()))
			return out
		}
	case ast.KindVariableDeclaration:
		if n.Type() != nil {
			r.syntax.annotated[r.span(n.Name())] = true
		}
		if ast.IsArrayBindingPattern(n.Name()) && n.Initializer() != nil {
			value := ast.SkipParentheses(n.Initializer())
			if ast.IsConstAssertion(value) {
				value = ast.SkipParentheses(value.Expression())
			}
			if ast.IsArrayLiteralExpression(value) {
				out = r.actions(out, n.Initializer())
				items := value.Elements()
				for i, binding := range n.Name().Elements() {
					if i < len(items) && ast.IsSpreadElement(items[i]) {
						items = nil
					}
					if !ast.IsBindingElement(binding) {
						continue
					}
					if binding.Initializer() != nil || !ast.IsIdentifier(binding.Name()) || binding.AsBindingElement().DotDotDotToken != nil {
						out = r.actions(out, binding)
						continue
					}
					if i < len(items) && !ast.IsOmittedExpression(items[i]) {
						r.write(r.span(binding.Name()), r.span(items[i]))
					}
					out = r.access(out, binding.Name(), ir.StoreName)
				}
				return out
			}
		}
		if ast.IsObjectBindingPattern(n.Name()) && n.Initializer() != nil {
			out = r.actions(out, n.Initializer())
			return r.destructure(out, n.Name(), r.span(n.Initializer()))
		}
		if ast.IsIdentifier(n.Name()) {
			name := n.Name()
			if x := n.Initializer(); x != nil {
				out = r.actions(out, x)
				at, input := r.span(name), r.span(x)
				reassigned := n.Type() != nil && r.syntax.constructors[input] && v.Reassigned[at]
				branches := v.Alternatives[input]
				conditional := n.Type() == nil && ast.IsVarConst(n) && len(branches) == 2 && r.syntax.constructors[branches[0]] && r.syntax.constructors[branches[1]]
				if (reassigned || conditional) && !v.CapturedWrites[at] && !r.repeated {
					if r.unreadInstances == nil {
						r.unreadInstances = map[Span]bool{}
					}
					r.unreadInstances[at] = true
				}
				r.recordArray(at, n, x)
				r.write(at, input)
				if !v.Reassigned[at] || !v.CapturedWrites[at] && v.Values[input].Op == ir.ObjectValue {
					v.CopyOrigin(at, input)
					if r.passed[at] && v.Origins[input].Root.End != 0 {
						r.passed[v.Origins[input].Root] = true
					}
				}
				if ast.IsVarConst(n) {
					v.Values[at] = ir.ValueExpr{Op: ir.AliasValue, Input: input}
				}
			}
			return r.access(out, name, ir.StoreName)
		}
	case ast.KindNullKeyword:
		r.syntax.nullish[r.span(n)] = true
		return out
	case ast.KindIdentifier:
		if n.Text() == "undefined" && len(r.f.Lexical.Lookup(n.Text(), r.span(n))) == 0 {
			r.syntax.nullish[r.span(n)] = true
		}
		if ast.IsDeclarationNameOrImportPropertyName(n) && !ast.IsShorthandPropertyAssignment(n.Parent) || ast.IsPropertyAccessExpression(n.Parent) && n.Parent.Name() == n {
			return out
		}
		if ast.IsAssignmentTarget(n) {
			return r.access(out, n, ir.StoreName)
		}
		site := r.binding(n)
		if r.unreadInstances[site] {
			delete(r.unreadInstances, site)
			if contains(r.body, site) && ast.IsPropertyAccessExpression(n.Parent) && n.Parent.Expression() == n && !ast.IsOptionalChain(n.Parent) {
				call := n.Parent.Parent
				if ast.IsCallExpression(call) && call.Expression() == n.Parent && directStatement(call) {
					if r.syntax.instanceReads == nil {
						r.syntax.instanceReads = map[Span]bool{}
					}
					r.syntax.instanceReads[r.span(n)] = true
				}
			}
		}
		if r.cleanupBindings[site] && r.syntax.annotated[site] {
			r.cleanupCheck(n, site)
		}
		if !v.Reassigned[site] || !r.repeated && contains(r.body, site) && v.Values[v.Origins[site].Root].Op == ir.ObjectValue {
			v.CopyOrigin(r.span(n), site)
		}
		v.Values[r.span(n)] = ir.ValueExpr{Op: ir.ValueName, Name: n.Text(), LocalScalar: r.localScalar(n, site)}
		return r.access(out, n, ir.LoadName)
	case ast.KindConditionalExpression:
		c := n.AsConditionalExpression()
		if v.Alternatives == nil {
			v.Alternatives = map[Span][]Span{}
		}
		v.Alternatives[r.span(n)] = []Span{r.span(c.WhenTrue), r.span(c.WhenFalse)}
		branch := &ir.FlowBranch{
			Condition: &ir.BranchCondition{Site: r.span(c.Condition), Actions: r.actions(nil, c.Condition)},
			Yes:       r.actions(nil, c.WhenTrue),
			No:        r.actions(nil, c.WhenFalse),
		}
		fresh := func(x *ast.Node) bool {
			x = ast.SkipParentheses(x)
			return ast.IsObjectLiteralExpression(x) || ast.IsConditionalExpression(x) && v.Origins[r.span(x)].Root.End != 0
		}
		if fresh(c.WhenTrue) && fresh(c.WhenFalse) {
			v.Origins[r.span(n)] = ir.ObjectOrigin{Root: r.span(n)}
		}
		return append(out, branch)
	case ast.KindNewExpression:
		if ast.IsIdentifier(n.Expression()) && len(n.Arguments()) == 0 && len(n.TypeArguments()) == 0 {
			if r.syntax.constructors == nil {
				r.syntax.constructors = map[Span]bool{}
			}
			r.syntax.constructors[r.span(n)] = true
		}
		v.Origins[r.span(n)] = ir.ObjectOrigin{Root: r.span(n)}
	case ast.KindObjectLiteralExpression:
		return r.literal(out, n)
	case ast.KindPropertyAccessExpression, ast.KindElementAccessExpression:
		out = r.receiver(out, n)
		kind := ir.LoadName
		if memberWrite(n) {
			kind = ir.StoreName
		}
		return r.member(out, r.span(n), kind)
	default:
		if ast.IsOuterExpression(n, ast.OEKParentheses|ast.OEKAssertions) {
			out = r.actions(out, n.Expression())
			v.CopyOrigin(r.span(n), r.span(n.Expression()))
			v.Values[r.span(n)] = ir.ValueExpr{Op: ir.AliasValue, Input: r.span(n.Expression())}
			return out
		}
	}
	n.ForEachChild(func(child *ast.Node) bool { out = r.actions(out, child); return false })
	if ast.IsCallExpression(n) {
		// A result assigned directly to a local can receive later stores,
		// including through an alias that erases the checker's static type.
		if ast.IsVariableDeclaration(n.Parent) && n.Parent.Initializer() == n && !ast.IsOptionalChain(n) && (len(n.Arguments()) == 0 && ast.IsIdentifier(n.Expression()) || ast.IsAccessExpression(n.Expression())) {
			v.Origins[r.span(n)] = ir.ObjectOrigin{Root: r.span(n)}
		}
		out = r.arrayCall(out, n)
		r.callbackInputs(n)
		out = r.snapshotArgument(out, n)
		// Invocation follows evaluation of the callee and all arguments.
		direct := directStatement(n) && !ast.IsOptionalChain(n)
		r.evaluated(r.span(n), ir.Evaluation{Direct: direct, Forwarder: direct && r.forwarder(n)})
		if len(n.Arguments()) >= 2 && ast.IsIdentifier(n.Expression()) {
			for _, arg := range n.Arguments() {
				if root := v.Origins[r.span(arg)].Root; root.End != 0 && r.passed[root] {
					r.syntax.calls = append(r.syntax.calls, r.span(n))
					if ast.IsOptionalChain(n) {
						r.syntax.optional[r.span(n)] = true
					} else {
						out = append(out, ir.FlowCall{Span: r.span(n)})
					}
					break
				}
			}
		}
	}
	return out
}

// A new test inside a loop can validate a value written by the previous
// iteration's cleanup. Record its operand, never a guessed narrowed type.
func (r *flowReader) cleanupCheck(n *ast.Node, decl Span) {
	for p := n.Parent; p != nil && !ast.IsFunctionLikeDeclaration(p); p = p.Parent {
		if !ast.IsIfStatement(p) && !ast.IsWhileStatement(p) {
			continue
		}
		test := ast.SkipParentheses(p.Expression())
		if !ast.IsInstanceOfExpression(test) {
			continue
		}
		left := ast.SkipParentheses(test.AsBinaryExpression().Left)
		if left != n && r.binding(left) == decl {
			r.syntax.cleanupChecks[r.span(n)] = r.span(left)
			return
		}
	}
}

func (r *flowReader) evaluated(site Span, event ir.Evaluation) {
	order := r.f.Values.Evaluations
	event.Body, event.Ordinal = r.body, len(order)+1
	order[site] = event
}

// +spec=The iterable and initializer run once. Continue reaches the next
// binding or update before the body is entered again.
// +link=component://docs/compiler/analysis.md#结构化控制流
func (r *flowReader) loop(out []ir.FlowAction, n *ast.Node) []ir.FlowAction {
	loop := &ir.FlowLoop{}
	var test, body, update, binding *ast.Node
	switch n.Kind {
	case ast.KindForStatement:
		s := n.AsForStatement()
		out = r.actions(out, s.Initializer)
		test, body, update = s.Condition, s.Statement, s.Incrementor
	case ast.KindWhileStatement:
		test, body = n.Expression(), n.AsWhileStatement().Statement
	case ast.KindDoStatement:
		test, body = n.Expression(), n.AsDoStatement().Statement
		loop.PostTest = true
	default:
		s := n.AsForInOrOfStatement()
		out = r.actions(out, s.Expression)
		binding, body = s.Initializer, s.Statement
		loop.Condition = &ir.BranchCondition{Site: r.span(s.Expression)}
	}
	prev := r.repeated
	r.repeated = true
	if loop.Condition == nil {
		switch {
		case test == nil || ast.SkipParentheses(test).Kind == ast.KindTrueKeyword:
			loop.Mode = ir.AlwaysLoop
		case ast.SkipParentheses(test).Kind == ast.KindFalseKeyword:
			loop.Mode = ir.NeverLoop
		default:
			loop.Condition = &ir.BranchCondition{Site: r.span(test), Actions: r.actions(nil, test)}
		}
	}
	loop.Body = r.actions(r.actions(nil, binding), body)
	loop.Update = r.actions(nil, update)
	r.repeated = prev
	return append(out, loop)
}

func (r *flowReader) selection(out []ir.FlowAction, s *ast.SwitchStatement) []ir.FlowAction {
	out = r.actions(out, s.Expression)
	sw := &ir.FlowSwitch{}
	seen := map[string]bool{}
	for _, node := range s.CaseBlock.AsCaseBlock().Clauses.Nodes {
		var c ir.FlowClause
		if ast.IsCaseClause(node) {
			x := node.AsCaseClause().Expression
			c.Condition = &ir.BranchCondition{Site: r.span(x), Actions: r.actions(nil, x)}
			switch x.Kind {
			case ast.KindTrueKeyword, ast.KindFalseKeyword, ast.KindNullKeyword, ast.KindStringLiteral, ast.KindNumericLiteral:
				key := r.text(x)
				c.Duplicate, seen[key] = seen[key], true
			}
		}
		for _, stmt := range node.Statements() {
			c.Body = r.actions(c.Body, stmt)
		}
		sw.Clauses = append(sw.Clauses, c)
	}
	return append(out, sw)
}

// A constructor can replace a readonly instance field before it escapes.
func stableFieldInitializer(field *ast.Node) bool {
	return field.Initializer() != nil && ast.HasSyntacticModifier(field, ast.ModifierFlagsReadonly) &&
		!ast.HasStaticModifier(field) && ast.IsClassLike(field.Parent) && ast.GetFirstConstructorWithBody(field.Parent) == nil
}
