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
}

func (d *Dialect) projectFlow() {
	r := flowReader{Dialect: d, reassigned: map[Span]bool{}}
	d.f.StructuredFlow = ir.StructuredFlow{{}}
	actions := r.actions(nil, d.file.AsNode())
	d.f.StructuredFlow[0].Actions = actions
	v := d.f.Values
	for site := range r.reassigned {
		// A captured write can execute outside the defining body's CFG.
		delete(v.WriteSources, site)
		delete(v.Values, site)
	}
	for _, params := range v.ParameterSites {
		for slot, entry := range params {
			if r.reassigned[entry] {
				params[slot] = Span{}
			}
		}
	}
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

func (r *flowReader) mutate(site Span, key string) {
	if site.End == 0 {
		return
	}
	v := r.f.Values
	if v.MutatedMembers == nil {
		v.MutatedMembers = map[Span]map[string]bool{}
	}
	if v.MutatedMembers[site] == nil {
		v.MutatedMembers[site] = map[string]bool{}
	}
	v.MutatedMembers[site][key] = true
}

// +spec=The TypeScript this parameter occupies no runtime argument slot.
// Unmodeled binding patterns still consume one. A rest value is an array.
func (r *flowReader) function(n *ast.Node) {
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
		a := &ir.FlowTry{Body: r.actions(nil, s.TryBlock), Finally: r.actions(nil, s.FinallyBlock)}
		if s.CatchClause != nil {
			a.Handlers = []ir.FlowHandler{{CatchAll: true, Body: r.actions(nil, s.CatchClause)}}
		}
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
	case ast.KindVariableDeclaration:
		if ast.IsIdentifier(n.Name()) {
			name := n.Name()
			if x := n.Initializer(); x != nil {
				out = r.actions(out, x)
				at, input := r.span(name), r.span(x)
				v.RecordWrite(at, input, v.Values[input])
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
			r.reassigned[r.binding(n)] = true
			return r.access(out, n, ir.StoreName)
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
	case ast.KindObjectLiteralExpression:
		v.Values[r.span(n)] = ir.ValueExpr{Op: ir.ObjectValue}
	case ast.KindPropertyAccessExpression, ast.KindElementAccessExpression:
		key := ""
		if ast.IsPropertyAccessExpression(n) {
			key = n.Name().Text()
			v.Values[r.span(n)] = ir.ValueExpr{Op: ir.MemberValue, Name: key, Selector: r.span(n.Name()), Input: r.span(n.Expression())}
		}
		if ast.IsAssignmentTarget(n) || ast.IsDeleteExpression(n.Parent) {
			site := r.binding(n.Expression())
			if site.End == 0 {
				site = r.span(n.Expression())
			}
			r.mutate(site, key)
		}
	default:
		if ast.IsOuterExpression(n, ast.OEKParentheses|ast.OEKAssertions) {
			v.Values[r.span(n)] = ir.ValueExpr{Op: ir.AliasValue, Input: r.span(n.Expression())}
		}
	}
	n.ForEachChild(func(child *ast.Node) bool { out = r.actions(out, child); return false })
	return out
}
