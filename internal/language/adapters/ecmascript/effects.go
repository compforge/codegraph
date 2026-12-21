package ecmascript

import (
	"slices"

	gts "github.com/odvcencio/gotreesitter"

	"github.com/compforge/codegraph/internal/frontend/syntax"
	"github.com/compforge/codegraph/internal/ir"
)

// Only one plain assignment with two parameter loads can prove an
// unconditional write. Defaults, branches and deferred bodies cannot.
func (r flowReader) parameterWrite(fn ir.FlowBody, body *gts.Node) {
	if fn.Async || fn.ResultSite.End == 0 || body.Type(r.lang) != "statement_block" || body.NamedChildCount() != 1 {
		return
	}
	stmt := body.NamedChild(0)
	if stmt.Type(r.lang) != "expression_statement" || stmt.NamedChildCount() != 1 || stmt.NamedChild(0).Type(r.lang) != "assignment_expression" {
		return
	}
	values := r.file.Values
	params := values.ParameterSites[fn.ResultSite]
	n := len(params)
	if n < 2 || len(fn.Actions) != n+3 {
		return
	}
	receiver, ok := fn.Actions[n].(ir.FlowAccess)
	value, vok := fn.Actions[n+1].(ir.FlowAccess)
	store, sok := fn.Actions[n+2].(ir.FlowAccess)
	if !ok || !vok || !sok || receiver.Kind != ir.LoadName || value.Kind != ir.LoadName || store.Kind != ir.StoreMember {
		return
	}
	write := values.MemberWrites[store.Span]
	if write.Name == "" || write.Receiver != receiver.Span || values.WriteSources[store.Span] != value.Span {
		return
	}
	slot := func(v ir.FlowVariable) int {
		for _, action := range fn.Actions[:n] {
			if a, ok := action.(ir.FlowAccess); ok && a.Kind == ir.StoreName && a.Variable == v {
				return slices.Index(params, a.Span)
			}
		}
		return -1
	}
	dst, src := slot(receiver.Variable), slot(value.Variable)
	if dst < 0 || src < 0 || dst == src {
		return
	}
	if values.ParameterWrites == nil {
		values.ParameterWrites = map[Span]ir.ParameterWrite{}
	}
	values.ParameterWrites[fn.ResultSite] = ir.ParameterWrite{Receiver: dst, Value: src, Name: write.Name}
}

// The write happens after all arguments have been evaluated. The load
// identifying its receiver remains at the original argument position.
func (r flowReader) callArguments(n *gts.Node, out *[]ir.FlowAction) {
	site := syntax.NodeSpan(n)
	values := r.file.Values
	call := values.Values[site]
	args := values.Arguments[site]
	if call.Op != ir.CallResult || call.Name == "" || call.Spread || len(args) == 0 || r.optionalCall(n) {
		return
	}
	if len(args) >= 2 {
		r.argumentWrites(n, site, out)
	}
	if n.Parent().Type(r.lang) != "expression_statement" {
		return
	}
	// +spec=Only a standalone call can assert an argument. The argument
	// has already run, so retain its test without replaying its actions.
	// +link=component://docs/languages.md#联合类型的条件收窄
	for slot, at := range args {
		arg := syntax.NodeAtExactRange(n, uint32(at.Start), uint32(at.End))
		expr, negate := r.unwrapCondition(arg)
		test := r.test(expr)
		if test == nil {
			continue
		}
		r.conditionAliases(test)
		test.Negate = test.Negate != negate
		test.Guard.AfterCall = &ir.ReturnGuard{Call: site, Slot: slot}
		*out = append(*out, ir.FlowAssume{Test: *test})
	}
}

func (r flowReader) argumentWrites(n *gts.Node, site Span, out *[]ir.FlowAction) {
	values := r.file.Values
	list := n.ChildByFieldName("arguments", r.lang)
	if list == nil {
		return
	}
	for i := 0; i < list.NamedChildCount(); i++ {
		arg := list.NamedChild(i)
		v, ok := r.variable(arg)
		if !ok {
			continue
		}
		at := syntax.NodeSpan(arg)
		if values.CallArguments == nil {
			values.CallArguments = map[Span]ir.CallArgument{}
		}
		values.CallArguments[at] = ir.CallArgument{Call: site, Captured: r.captured(v)}
		*out = append(*out, ir.FlowAccess{Kind: ir.CallArgumentSite, Variable: v, Span: at})
	}
}
