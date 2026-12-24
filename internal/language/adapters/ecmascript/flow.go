package ecmascript

import (
	"github.com/buke/typescript-go-internal/v7/pkg/ast"

	"github.com/compforge/codegraph/internal/ir"
)

// Keep the SDK tree local to extraction. Scope lookup distinguishes two
// bindings with the same spelling before their loads enter the shared CFG.
type flowReader struct {
	*Dialect
	reassigned map[Span]bool
	origins    map[Span]ir.ObjectOrigin
	parameters map[Span]bool
	keys       map[string]bool
	body       Span
	seeds      []ir.FlowAction
	slots      map[ir.FlowVariable]Span
	uncertain  bool
}

func (d *Dialect) projectFlow() {
	v := d.f.Values
	v.MemberWrites = map[Span]ir.MemberStore{}
	v.Origins = map[Span]ir.ObjectOrigin{}
	v.MemberRoots = map[Span]Span{}
	v.MemberPaths = map[Span]ir.MemberPath{}
	v.Evaluations = map[Span]ir.Evaluation{}
	v.CapturedWrites = map[Span]bool{}
	r := flowReader{Dialect: d, reassigned: map[Span]bool{}, origins: v.Origins,
		parameters: map[Span]bool{}, keys: map[string]bool{},
		slots: map[ir.FlowVariable]Span{}, body: d.span(d.file.AsNode())}
	r.indexWrites(d.file.AsNode())
	d.f.StructuredFlow = ir.StructuredFlow{{}}
	actions := r.actions(nil, d.file.AsNode())
	d.f.StructuredFlow[0].Actions = append(r.seeds, actions...)
	for i, decl := range d.f.Declarations {
		if decl.Kind == "variable" && r.reassigned[decl.NameSpan] {
			d.f.Declarations[i].Callable = false
		}
	}
}

func (r *flowReader) access(out []ir.FlowAction, n *ast.Node, kind ir.AccessKind) []ir.FlowAction {
	at := r.span(n)
	if variable, ok := r.f.Lexical.FlowVariable(n.Text(), at); ok {
		return append(out, ir.FlowAccess{Variable: variable, Span: at, Kind: kind})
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
func (r *flowReader) function(n *ast.Node) {
	nested := *r
	r = &nested
	r.body, r.seeds, r.slots, r.uncertain = r.span(n), nil, map[ir.FlowVariable]Span{}, false
	body := ir.FlowBody{ResultSite: r.bodies[n], DeclaredResult: n.Type() != nil, Async: ast.IsAsyncFunction(n)}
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
			r.origins[entry] = ir.ObjectOrigin{Root: entry}
			r.parameters[entry] = true
			body.Actions = r.access(body.Actions, p.Name(), ir.StoreName)
		}
		params = append(params, entry)
	}
	if body.ResultSite.End != 0 {
		r.f.Values.ParameterSites[body.ResultSite] = params
	}
	body.Actions = r.actions(body.Actions, n.Body())
	if !ast.IsBlock(n.Body()) {
		body.Actions = append(body.Actions, ir.FlowJump{Kind: ir.Return, Result: r.span(n.Body())})
	}
	body.Actions = append(r.seeds, body.Actions...)
	r.f.StructuredFlow = append(r.f.StructuredFlow, body)
}

func (r *flowReader) actions(out []ir.FlowAction, n *ast.Node) []ir.FlowAction {
	if n == nil || ast.IsTypeNode(n) || ast.IsImportDeclaration(n) || ast.IsExportDeclaration(n) {
		return out
	}
	if ast.IsFunctionLikeDeclaration(n) {
		if n.Body() != nil {
			r.function(n)
		}
		return out
	}
	v := r.f.Values
	switch n.Kind {
	case ast.KindIfStatement:
		s := n.AsIfStatement()
		return append(out, &ir.FlowBranch{
			Condition: &ir.BranchCondition{Site: r.span(s.Expression), Actions: r.actions(nil, s.Expression)},
			Yes:       r.actions(nil, s.ThenStatement),
			No:        r.actions(nil, s.ElseStatement),
		})
	case ast.KindTryStatement:
		s := n.AsTryStatement()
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
			if x := n.Expression(); x != nil && x.Kind != ast.KindNullKeyword {
				jump.Result = r.span(x)
			}
		}
		return append(r.actions(out, n.Expression()), jump)
	case ast.KindForOfStatement, ast.KindForInStatement, ast.KindForStatement, ast.KindDoStatement, ast.KindWhileStatement, ast.KindSwitchStatement:
		// An unmodeled transfer must not certify a complete return summary.
		out = append(out, ir.FlowInvalidation{MayJump: true})
		prev := r.uncertain
		r.uncertain = true
		defer func() { r.uncertain = prev }()
	case ast.KindBinaryExpression:
		b := n.AsBinaryExpression()
		switch b.OperatorToken.Kind {
		case ast.KindAmpersandAmpersandToken, ast.KindBarBarToken, ast.KindQuestionQuestionToken:
			return append(out, &ir.FlowBranch{Condition: &ir.BranchCondition{Site: r.span(b.Left), Actions: r.actions(nil, b.Left)}, Yes: r.actions(nil, b.Right)})
		case ast.KindEqualsToken:
			left := ast.SkipOuterExpressions(b.Left, ast.OEKAll)
			if ast.IsIdentifier(left) {
				out = r.actions(out, b.Right)
				if !r.uncertain {
					r.write(r.span(left), r.span(b.Right))
				}
				return r.access(out, left, ir.StoreName)
			}
			if ast.IsPropertyAccessExpression(left) || ast.IsElementAccessExpression(left) {
				out = r.receiver(out, left)
				out = r.actions(out, b.Right)
				if !r.uncertain {
					r.write(r.span(left), r.span(b.Right))
				}
				out = r.member(out, r.span(left), ir.StoreName)
				r.recordAssignment(n, left, b.Right)
				return out
			}
		}
	case ast.KindVariableDeclaration:
		if ast.IsObjectBindingPattern(n.Name()) && n.Initializer() != nil {
			out = r.actions(out, n.Initializer())
			return r.destructure(out, n.Name(), r.span(n.Initializer()))
		}
		if ast.IsIdentifier(n.Name()) {
			name := n.Name()
			if x := n.Initializer(); x != nil {
				out = r.actions(out, x)
				at, input := r.span(name), r.span(x)
				r.write(at, input)
				if !r.reassigned[at] {
					r.origins[at] = r.origins[input]
				}
				if ast.IsVarConst(n) {
					v.Values[at] = ir.ValueExpr{Op: ir.AliasValue, Input: input}
				}
			}
			return r.access(out, name, ir.StoreName)
		}
	case ast.KindIdentifier:
		if ast.IsDeclarationNameOrImportPropertyName(n) && !ast.IsShorthandPropertyAssignment(n.Parent) || ast.IsPropertyAccessExpression(n.Parent) && n.Parent.Name() == n {
			return out
		}
		if ast.IsAssignmentTarget(n) {
			return r.access(out, n, ir.StoreName)
		}
		site := r.binding(n)
		if !r.reassigned[site] {
			r.origins[r.span(n)] = r.origins[site]
		}
		v.Values[r.span(n)] = ir.ValueExpr{Op: ir.ValueName, Name: n.Text()}
		return r.access(out, n, ir.LoadName)
	case ast.KindConditionalExpression:
		c := n.AsConditionalExpression()
		if v.Alternatives == nil {
			v.Alternatives = map[Span][]Span{}
		}
		v.Alternatives[r.span(n)] = []Span{r.span(c.WhenTrue), r.span(c.WhenFalse)}
		return append(out, &ir.FlowBranch{
			Condition: &ir.BranchCondition{Site: r.span(c.Condition), Actions: r.actions(nil, c.Condition)},
			Yes:       r.actions(nil, c.WhenTrue),
			No:        r.actions(nil, c.WhenFalse),
		})
	case ast.KindNewExpression:
		r.origins[r.span(n)] = ir.ObjectOrigin{Root: r.span(n)}
	case ast.KindObjectLiteralExpression:
		r.origins[r.span(n)] = ir.ObjectOrigin{Root: r.span(n)}
		v.Values[r.span(n)] = ir.ValueExpr{Op: ir.ObjectValue}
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
			r.origins[r.span(n)] = r.origins[r.span(n.Expression())]
			v.Values[r.span(n)] = ir.ValueExpr{Op: ir.AliasValue, Input: r.span(n.Expression())}
			return out
		}
	}
	n.ForEachChild(func(child *ast.Node) bool { out = r.actions(out, child); return false })
	if ast.IsCallExpression(n) {
		// Invocation follows evaluation of the callee and all arguments.
		direct := directStatement(n) && !ast.IsOptionalChain(n)
		r.evaluated(r.span(n), ir.Evaluation{Direct: direct, Forwarder: direct && r.forwarder(n)})
	}
	return out
}

func (r *flowReader) evaluated(site Span, event ir.Evaluation) {
	order := r.f.Values.Evaluations
	event.Body, event.Ordinal = r.body, len(order)+1
	order[site] = event
}
