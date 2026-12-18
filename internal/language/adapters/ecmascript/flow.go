package ecmascript

import (
	gts "github.com/odvcencio/gotreesitter"

	"github.com/compforge/codegraph/internal/frontend/syntax"
	"github.com/compforge/codegraph/internal/ir"
)

type flowReader struct {
	file           *Facts
	lang           *gts.Language
	program        *ir.StructuredFlow
	parameters     map[Span][]ir.FlowAction
	collectReturns bool
}

func extractFlow(f *Facts, tree *gts.Tree) ir.StructuredFlow {
	program := ir.StructuredFlow{{}}
	r := flowReader{file: f, lang: tree.Language(), program: &program, parameters: map[Span][]ir.FlowAction{}}
	// Parameters enter the function already initialized, before block locals.
	for _, b := range f.Lexical.Bindings {
		if b.Kind != "parameter" || f.Lexical.Scopes[b.Scope].Kind != "function" {
			continue
		}
		owner := f.Lexical.Scopes[b.Scope].Span
		r.parameters[owner] = append(r.parameters[owner], ir.FlowAccess{Kind: ir.StoreName, Span: b.NameSite, Variable: ir.FlowVariable{Name: b.Name, Scope: b.Scope}})
	}
	var module []ir.FlowAction
	r.walk(tree.RootNode(), &module)
	program[0].Actions = module
	return program
}

// Imports and hoisted declarations already have stable lexical identities.
// Only local storage participates in flow-sensitive writes and guards.
func (r flowReader) variable(n *gts.Node) (ir.FlowVariable, bool) {
	if n != nil && n.Type(r.lang) == "identifier" {
		name := n.Text(r.file.Source)
		bs := r.file.Lexical.Lookup(name, syntax.NodeSpan(n))
		if len(bs) == 1 && (bs[0].Kind == "local" || bs[0].Kind == "parameter") {
			return ir.FlowVariable{Name: name, Scope: bs[0].Scope}, true
		}
	}
	return ir.FlowVariable{}, false
}

func (r flowReader) walk(n *gts.Node, out *[]ir.FlowAction) {
	if n == nil {
		return
	}
	field := func(key string) *gts.Node { return n.ChildByFieldName(key, r.lang) }
	kind := n.Type(r.lang)
	switch kind {
	case "import_statement", "type_annotation", "type_alias_declaration", "interface_declaration", "type_arguments", "type_parameters", "comment":
		return
	case "function_declaration", "generator_function_declaration", "function_expression", "generator_function", "arrow_function", "method_definition":
		r.function(n, field("body"))
		return
	case "if_statement", "ternary_expression":
		r.split(field("condition"), field("consequence"), field("alternative"), out)
		return
	case "binary_expression":
		if op := field("operator"); op != nil {
			switch op.Text(r.file.Source) {
			case "&&":
				r.split(field("left"), field("right"), nil, out)
				return
			case "||":
				r.split(field("left"), nil, field("right"), out)
				return
			case "??":
				r.walk(field("left"), out)
				*out = append(*out, ir.FlowInvalidation{Barrier: ir.InvalidateAll})
				return
			}
		}
	case "return_statement":
		var value *gts.Node
		for i := 0; i < n.NamedChildCount(); i++ {
			if child := n.NamedChild(i); child.Type(r.lang) != "comment" {
				value = child
				break
			}
		}
		r.returnValue(value, out)
		return
	case "throw_statement":
		for i := 0; i < n.NamedChildCount(); i++ {
			r.walk(n.NamedChild(i), out)
		}
		*out = append(*out, ir.FlowJump{Kind: ir.Throw})
		return
	case "for_statement", "for_in_statement", "do_statement", "while_statement":
		r.loop(n, out)
		return
	case "break_statement", "continue_statement":
		if field("label") != nil {
			*out = append(*out, ir.FlowInvalidation{Barrier: ir.InvalidateAll, MayJump: true})
			return
		}
		if kind == "break_statement" {
			*out = append(*out, ir.FlowJump{Kind: ir.Break})
			return
		}
		*out = append(*out, ir.FlowJump{Kind: ir.Continue})
		return
	case "switch_statement":
		r.selection(n, out)
		return
	case "try_statement":
		region := &ir.FlowTry{}
		r.walk(field("body"), &region.Body)
		if clause := field("handler"); clause != nil {
			handler := ir.FlowHandler{CatchAll: true}
			param := clause.ChildByFieldName("parameter", r.lang)
			if v, ok := r.variable(param); ok {
				handler.Body = append(handler.Body, ir.FlowAccess{Kind: ir.StoreName, Variable: v, Span: syntax.NodeSpan(param)})
			} else if param != nil {
				r.walk(param, &handler.Body)
			}
			r.walk(clause.ChildByFieldName("body", r.lang), &handler.Body)
			region.Handlers = append(region.Handlers, handler)
		}
		r.walk(field("finalizer"), &region.Finally)
		*out = append(*out, region)
		return
	case "labeled_statement", "with_statement":
		// A compound statement may also hide an abrupt loop transfer.
		*out = append(*out, ir.FlowInvalidation{Barrier: ir.InvalidateAll, MayJump: true})
		return
	case "unary_expression":
		if op := field("operator"); op != nil && op.Text(r.file.Source) == "delete" {
			r.walk(field("argument"), out)
			r.memberWrite(field("argument"), out)
			return
		}
	case "identifier":
		if v, ok := r.variable(n); ok {
			*out = append(*out, ir.FlowAccess{Kind: ir.LoadName, Variable: v, Span: syntax.NodeSpan(n)})
		}
		return
	case "variable_declarator", "assignment_expression", "augmented_assignment_expression", "update_expression":
		left, right := field("left"), field("right")
		if kind == "variable_declarator" {
			left, right = field("name"), field("value")
		}
		if kind == "update_expression" {
			left = field("argument")
		}
		if left != nil && left.Type(r.lang) != "identifier" {
			r.walk(left, out)
		}
		r.walk(right, out)
		if v, ok := r.variable(left); ok {
			site := syntax.NodeSpan(left)
			*out = append(*out, ir.FlowAccess{Kind: ir.StoreName, Variable: v, Span: site})
			// Immutable aliases already have an initializer in ValueFlow.
			copyValue := kind == "assignment_expression" || kind == "variable_declarator" && r.file.Values.Values[site].Op != ir.AliasValue
			if copyValue && right != nil {
				input := syntax.InitializerSite(right, r.lang)
				expr := r.file.Values.Values[input]
				if right.Type(r.lang) == "identifier" {
					expr = ir.ValueExpr{Op: ir.ValueName, Name: right.Text(r.file.Source)}
				}
				switch expr.Op {
				case ir.ValueName, ir.MemberValue, ir.ChoiceValue, ir.AliasValue:
					r.file.Values.RecordCopy(site, input, expr)
				}
			}
		} else if left != nil && (left.Type(r.lang) == "member_expression" || left.Type(r.lang) == "subscript_expression") {
			r.memberWrite(left, out)
		} else if left != nil && (left.Type(r.lang) == "array_pattern" || left.Type(r.lang) == "object_pattern") {
			*out = append(*out, ir.FlowInvalidation{Barrier: ir.InvalidateAll})
		}
		return
	}
	for i := 0; i < n.NamedChildCount(); i++ {
		r.walk(n.NamedChild(i), out)
	}
}

func (r flowReader) split(condition, yes, no *gts.Node, out *[]ir.FlowAction) {
	arms := &ir.FlowBranch{Condition: r.condition(condition)}
	r.walk(yes, &arms.Yes)
	r.walk(no, &arms.No)
	*out = append(*out, arms)
}

func (r flowReader) condition(n *gts.Node) *ir.BranchCondition {
	c := &ir.BranchCondition{Site: syntax.NodeSpan(n)}
unwrap:
	for n != nil && n.NamedChildCount() == 1 {
		switch n.Type(r.lang) {
		case "parenthesized_expression":
		case "unary_expression":
			if op := n.ChildByFieldName("operator", r.lang); op == nil || op.Text(r.file.Source) != "!" {
				break unwrap
			}
			c.Negate = !c.Negate
		default:
			break unwrap
		}
		n = n.NamedChild(0)
	}
	if n != nil && n.Type(r.lang) == "binary_expression" {
		if op := n.ChildByFieldName("operator", r.lang); op != nil {
			switch op.Text(r.file.Source) {
			case "&&", "||":
				c.Or = op.Text(r.file.Source) == "||"
				c.Left = r.condition(n.ChildByFieldName("left", r.lang))
				c.Right = r.condition(n.ChildByFieldName("right", r.lang))
				return c
			}
		}
	}
	r.walk(n, &c.Actions)
	c.Test = r.test(n)
	return c
}

func (r flowReader) test(n *gts.Node) *ir.BranchTest {
	if n == nil || n.HasError() {
		return nil
	}
	if n.Type(r.lang) == "member_expression" {
		return r.memberTest(n, ir.Predicate{Kind: ir.Truthiness}, false)
	}
	if n.Type(r.lang) != "binary_expression" {
		return nil
	}
	op := n.ChildByFieldName("operator", r.lang)
	if op == nil {
		return nil
	}
	switch op.Text(r.file.Source) {
	case "in":
		key, ok := literal(n.ChildByFieldName("left", r.lang), r.lang, r.file.Source)
		if !ok || key.Kind != "string" || key.Value == "" {
			return nil
		}
		return r.receiverTest(n.ChildByFieldName("right", r.lang), ir.Predicate{Kind: ir.PropertyPresence, Member: key.Value}, false)
	case "===", "!==":
		left, right := n.ChildByFieldName("left", r.lang), n.ChildByFieldName("right", r.lang)
		if right != nil && right.Type(r.lang) == "member_expression" {
			left, right = right, left
		}
		return r.discriminant(left, right, op.Text(r.file.Source) == "!==")
	case "instanceof":
	default:
		return nil
	}
	v, ok := r.variable(n.ChildByFieldName("left", r.lang))
	typ := n.ChildByFieldName("right", r.lang)
	if !ok || typ == nil {
		return nil
	}
	operand := ir.ValueExpr{Op: ir.ValueName, Input: syntax.NodeSpan(typ)}
	switch typ.Type(r.lang) {
	case "identifier":
		operand.Name = typ.Text(r.file.Source)
	case "member_expression":
		obj, prop := typ.ChildByFieldName("object", r.lang), typ.ChildByFieldName("property", r.lang)
		if obj == nil || obj.Type(r.lang) != "identifier" || prop == nil {
			return nil
		}
		operand.Qualifier, operand.Name = obj.Text(r.file.Source), prop.Text(r.file.Source)
		operand.Input = syntax.NodeSpan(obj)
	default:
		return nil
	}
	return &ir.BranchTest{Guard: ir.Guard{Variable: v, Operand: syntax.NodeSpan(typ), Predicate: ir.Predicate{Kind: ir.InstanceOf}}, Operand: operand}
}

func (r flowReader) loop(n *gts.Node, out *[]ir.FlowAction) {
	field := func(key string) *gts.Node { return n.ChildByFieldName(key, r.lang) }
	kind := n.Type(r.lang)
	loop := &ir.FlowLoop{PostTest: kind == "do_statement"}
	condition := field("condition")
	if kind == "for_in_statement" {
		// Evaluate the iterable once. The target is written only on success.
		condition = field("right")
		r.walk(condition, out)
		loop.Condition = &ir.BranchCondition{Site: syntax.NodeSpan(condition)}
		left := field("left")
		if v, ok := r.variable(left); ok {
			loop.Body = append(loop.Body, ir.FlowAccess{Kind: ir.StoreName, Variable: v, Span: syntax.NodeSpan(left)})
		} else if left != nil && left.Type(r.lang) != "identifier" {
			loop.Body = append(loop.Body, ir.FlowInvalidation{Barrier: ir.InvalidateAll})
		}
	} else {
		r.walk(field("initializer"), out)
		loop.Condition = r.condition(condition)
		test := condition
		for test != nil && test.Type(r.lang) == "parenthesized_expression" && test.NamedChildCount() == 1 {
			test = test.NamedChild(0)
		}
		switch {
		case test == nil || test.Type(r.lang) == "empty_statement" || test.Type(r.lang) == "true":
			loop.Mode = ir.AlwaysLoop
		case test.Type(r.lang) == "false":
			loop.Mode = ir.NeverLoop
		}
		r.walk(field("increment"), &loop.Update)
	}
	r.walk(field("body"), &loop.Body)
	*out = append(*out, loop)
}

func (r flowReader) function(n, body *gts.Node) {
	if body == nil {
		return
	}
	fn := ir.FlowBody{Actions: r.parameters[syntax.NodeSpan(n)]}
	fn.ResultSite, fn.Async = r.resultOwner(n)
	r.collectReturns = fn.ResultSite.End != 0
	if n.Type(r.lang) == "arrow_function" && body.Type(r.lang) != "statement_block" {
		r.returnValue(body, &fn.Actions)
	} else {
		r.walk(body, &fn.Actions)
	}
	if len(fn.Actions) > 0 {
		*r.program = append(*r.program, fn)
	}
}

// An annotation owns the contract even if its type cannot be resolved.
// Generator calls return iterators, not the value of a return statement.
func (r flowReader) resultOwner(n *gts.Node) (Span, bool) {
	if n.HasError() || n.ChildByFieldName("return_type", r.lang) != nil {
		return Span{}, false
	}
	var async bool
	for i := 0; i < n.ChildCount(); i++ {
		switch n.Child(i).Type(r.lang) {
		case "async":
			async = true
		case "*":
			return Span{}, false
		}
	}
	var name *gts.Node
	switch n.Type(r.lang) {
	case "method_definition", "function_declaration":
		name = n.ChildByFieldName("name", r.lang)
	case "function_expression", "arrow_function":
		p := n.Parent()
		if p == nil || p.ChildByFieldName("type", r.lang) != nil {
			return Span{}, false
		}
		switch p.Type(r.lang) {
		case "arguments":
			// Inline callbacks retain the surrounding declaration as their
			// public owner. Their result facts need a separate lexical key.
			if n.ChildByFieldName("type_parameters", r.lang) == nil {
				name = n
			}
		case "variable_declarator":
			name = p.ChildByFieldName("name", r.lang)
		case "pair":
			name = p.ChildByFieldName("key", r.lang)
		}
	}
	return syntax.NodeSpan(name), async
}

func (r flowReader) returnValue(value *gts.Node, out *[]ir.FlowAction) {
	r.walk(value, out)
	exit := ir.FlowJump{Kind: ir.Return}
	if r.collectReturns && value != nil && !nullish(r.file, r.lang, value) {
		exit.Result = syntax.NodeSpan(value)
		if value.Type(r.lang) == "identifier" {
			r.file.Values.Values[exit.Result] = ir.ValueExpr{Op: ir.ValueName, Name: value.Text(r.file.Source)}
		}
	}
	*out = append(*out, exit)
}
