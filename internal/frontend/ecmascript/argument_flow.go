package ecmascript

import (
	"github.com/buke/typescript-go-internal/v7/pkg/ast"

	"github.com/compforge/codegraph/internal/frontend/ecmascript/tsprogram"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +spec=Snapshot a single written field at argument evaluation. A later
// mutation cannot change the operand passed to this application.
// +link=component://docs/compiler/analysis.md#泛型实参推导
func (r *flowReader) snapshotArgument(out []ir.FlowAction, n *ast.Node) []ir.FlowAction {
	if len(n.Arguments()) != 1 || len(n.TypeArguments()) != 0 || !ast.IsIdentifier(n.Expression()) || ast.IsOptionalChain(n) {
		return out
	}
	arg := n.Arguments()[0]
	if !ast.IsIdentifier(arg) {
		return out
	}
	decl := r.binding(arg)
	v := r.f.Values
	at := r.span(arg)
	root := r.origins[at].Root
	obj, ok := v.Literals[root]
	if !ok || obj.Shape != nil || len(obj.Fields) != 1 || len(r.written[root]) == 0 || !contains(r.body, root) || v.Reassigned[decl] || r.syntax.annotated[decl] {
		return out
	}
	for key := range obj.Fields {
		slot := r.slot(root, key)
		if r.slots[slot].End == 0 {
			return out
		}
		access := ir.FlowAccess{Span: at, Variable: slot, Kind: ir.LoadName, Snapshot: true}
		if r.syntax.arguments == nil {
			r.syntax.arguments = map[Span]ir.FlowAccess{}
		}
		r.syntax.arguments[r.span(n)] = access
		out = append(out, access)
	}
	return out
}

// +spec=Keep concrete return expressions separate when the checker can
// collapse structurally compatible classes. The SDK verifies the actual
// signature, library declaration and array layer before using any result.
// +link=component://docs/compiler/analysis.md#回调返回类型
func (r *flowReader) callbackInputs(n *ast.Node) {
	if len(n.Arguments()) != 1 || len(n.TypeArguments()) != 0 || ast.IsOptionalChain(n) {
		return
	}
	arg := ast.SkipParentheses(n.Arguments()[0])
	fn := ast.SkipParentheses(n.Expression())
	at := r.span(n)
	var inputs []arrayInput
	switch {
	case ast.IsIdentifier(fn) && ast.IsArrayLiteralExpression(arg) && len(arg.Elements()) > 1:
		for _, item := range arg.Elements() {
			arrow := ast.SkipParentheses(item)
			if !inlineResult(arrow) || len(arrow.Parameters()) != 0 {
				return
			}
			inputs = append(inputs, arrayInput{site: r.span(arrow.Body())})
		}
	case ast.IsPropertyAccessExpression(fn) && fn.Name().Text() == "flatMap" && ast.IsElementAccessExpression(n.Parent) && n.Parent.Expression() == n && inlineResult(arg):
		test := ast.SkipParentheses(arg.Body())
		if !ast.IsConditionalExpression(test) {
			return
		}
		at = r.span(n.Parent)
		c := test.AsConditionalExpression()
		for _, branch := range []*ast.Node{c.WhenTrue, c.WhenFalse} {
			part := ast.SkipParentheses(branch)
			array := ast.IsArrayLiteralExpression(part)
			if array && len(part.Elements()) == 0 {
				continue
			}
			inputs = append(inputs, arrayInput{site: r.span(part), spread: array})
		}
	default:
		return
	}
	if len(inputs) < 2 {
		return
	}
	if r.syntax.callbackInputs == nil {
		r.syntax.callbackInputs = map[Span][]arrayInput{}
	}
	r.syntax.callbackInputs[at] = inputs
}

func inlineResult(n *ast.Node) bool {
	return ast.IsArrowFunction(n) && n.Type() == nil && !ast.IsAsyncFunction(n) && len(n.TypeParameters()) == 0 && !ast.IsBlock(n.Body())
}

func (p *receiverFlow) genericApplication(fn Span) (known, stable bool) {
	targets := p.graph.Resolution.Names[ir.SourceLocation{Path: p.path, Span: fn}].Targets
	if len(targets) != 1 || !targets[0].IsDeclaration() || targets[0].Confidence != ir.Exact {
		return false, false
	}
	t := targets[0]
	owner := p.graph.Scope.Files[t.Path]
	name := owner.Declarations[t.Declaration].NameSpan
	if owner.Values == nil {
		return false, false
	}
	syntax, ok := owner.Values.Syntax.(*valueSyntax)
	if !ok || !syntax.genericResults[name] {
		return false, false
	}
	return true, !owner.Values.Reassigned[name]
}

// The SDK verifies the generic signature and its data property. The
// adapter verifies which application and which actual writes reached it.
func (p *receiverFlow) argumentValues(fn Span, access ir.FlowAccess) ([]tsprogram.Projection, bool, error) {
	known, stable := p.genericApplication(fn)
	if !stable {
		return nil, known, nil
	}
	if err := p.Analyze(p.ctx); err != nil {
		return nil, false, err
	}
	defs := p.graph.Index.Reaching[p.path].Snapshots[access]
	root, key := access.Variable.Receiver, access.Variable.Name
	if len(defs.Sites) == 1 && defs.Sites[0] == root && !defs.MayBeUnbound {
		return nil, false, nil
	}
	if defs.MayBeUnbound || p.writes.Resolver.Mutated(ir.SourceLocation{Path: p.path, Span: root}, key, ir.SourceLocation{Path: p.path, Span: access.Span}) || p.uncertain[ir.FlowVariable{Receiver: root, Name: key}] {
		return nil, true, nil
	}
	var inputs []Span
	for _, store := range defs.Sites {
		source := p.values.WriteSources[store]
		if store == root {
			source = p.values.Literals[root].Fields[key].Value
		}
		if input := p.setters[store]; input.End != 0 {
			source = input
		}
		inputs = append(inputs, source)
	}
	values, err := p.join(inputs, false)
	if err != nil {
		return nil, false, err
	}
	var out []tsprogram.Projection
	for _, at := range values.sites {
		out = append(out, tsprogram.Projection{Operand: pkg.Location{Path: p.path, StartByte: at.Start, EndByte: at.End}, ArgumentField: key})
	}
	return out, true, nil
}
