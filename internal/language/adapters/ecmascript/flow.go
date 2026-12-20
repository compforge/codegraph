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
	body           Span
	capture        func(ir.FlowAccess)
	capturedWrites map[ir.FlowVariable]bool
	initializers   map[ir.FlowVariable]*gts.Node
	fieldWrites    map[Span]map[string]bool
}

func extractFlow(f *Facts, tree *gts.Tree) ir.StructuredFlow {
	program := ir.StructuredFlow{{}}
	r := flowReader{
		file: f, lang: tree.Language(), program: &program,
		initializers: map[ir.FlowVariable]*gts.Node{},
		parameters:   map[Span][]ir.FlowAction{}, capturedWrites: map[ir.FlowVariable]bool{},
	}
	// Parameters enter the function already initialized, before block locals.
	for _, b := range f.Lexical.Bindings {
		if b.Kind != "parameter" || f.Lexical.Scopes[b.Scope].Kind != "function" {
			continue
		}
		owner := f.Lexical.Scopes[b.Scope].Span
		r.parameters[owner] = append(r.parameters[owner], ir.FlowAccess{Kind: ir.StoreName, Span: b.NameSite, Variable: ir.FlowVariable{Name: b.Name, Scope: b.Scope}})
	}
	var module []ir.FlowAction
	if len(f.Values.FieldInitializers) != 0 {
		r.fieldWrites = map[Span]map[string]bool{}
	}
	r.walk(tree.RootNode(), &module)
	// A readonly field can still be assigned in its constructor.
	if len(r.fieldWrites) != 0 {
		for _, d := range f.Declarations {
			if d.Kind == "field" && d.Parent >= 0 {
				writes := r.fieldWrites[f.Declarations[d.Parent].NameSpan]
				if writes[""] || writes[d.Name] {
					delete(f.Values.FieldInitializers, d.NameSpan)
				}
			}
		}
	}
	// Independent bodies have no execution order. A nested writer can
	// replace a captured value even when the outer CFG sees no store.
	if len(r.capturedWrites) != 0 {
		f.Values.CapturedWrites = r.capturedWrites
		for site := range f.Values.WriteSources {
			if _, member := f.Values.MemberWrites[site]; member {
				continue
			}
			name := string(f.Source[site.Start:site.End])
			if bs := f.Lexical.Lookup(name, site); len(bs) == 1 && r.capturedWrites[ir.FlowVariable{Name: name, Scope: bs[0].Scope}] {
				delete(f.Values.WriteSources, site)
			}
		}
	}
	program[0].Actions = module
	return program
}

// Imports and hoisted declarations already have stable lexical identities.
// Only local storage participates in flow-sensitive writes and guards.
func (r flowReader) variable(n *gts.Node) (ir.FlowVariable, bool) {
	if n != nil && (n.Type(r.lang) == "identifier" || n.Type(r.lang) == "shorthand_property_identifier_pattern") {
		name := n.Text(r.file.Source)
		bs := r.file.Lexical.Lookup(name, syntax.NodeSpan(n))
		if len(bs) == 1 && (bs[0].Kind == "local" || bs[0].Kind == "parameter") {
			return ir.FlowVariable{Name: name, Scope: bs[0].Scope}, true
		}
	}
	return ir.FlowVariable{}, false
}

// A bare local has no declaration type to query. Place its typeof operand
// in the surrounding flow, including the capture boundary of a callback.
func (r flowReader) queryLoads(annotation *gts.Node, out *[]ir.FlowAction) {
	if annotation == nil {
		return
	}
	syntax.Walk(annotation, func(n *gts.Node) {
		if n.Type(r.lang) != "type_query" || n.NamedChildCount() != 1 {
			return
		}
		base := n.NamedChild(0)
		if base.Type(r.lang) != "identifier" {
			return
		}
		site, name := syntax.NodeSpan(base), base.Text(r.file.Source)
		bs := r.file.Lexical.Lookup(name, site)
		if len(bs) == 1 && bs[0].Kind == "local" && bs[0].Span == bs[0].NameSite {
			r.file.Values.Values[site] = ir.ValueExpr{Op: ir.ValueName, Name: name}
			r.walk(base, out)
		}
	})
}

func (r flowReader) walk(n *gts.Node, out *[]ir.FlowAction) {
	if n == nil {
		return
	}
	field := func(key string) *gts.Node { return n.ChildByFieldName(key, r.lang) }
	kind := n.Type(r.lang)
	switch kind {
	case "type_alias_declaration":
		r.queryLoads(field("value"), out)
		return
	case "import_statement", "type_annotation", "interface_declaration", "type_arguments", "type_parameters", "comment":
		return
	case "function_declaration", "generator_function_declaration", "function_expression", "generator_function", "arrow_function", "method_definition":
		r.function(n, field("body"), out)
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
				r.fallback(n, out)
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
			r.memberWrite(field("argument"), nil, out)
			return
		}
	case "identifier":
		if v, ok := r.variable(n); ok {
			read := ir.FlowAccess{Kind: ir.LoadName, Variable: v, Span: syntax.NodeSpan(n)}
			*out = append(*out, read)
			if r.capture != nil && v.Scope != 0 && r.captured(v) {
				read.Kind = ir.CaptureName
				r.capture(read)
			}
		}
		return
	case "assignment_pattern", "object_assignment_pattern":
		r.fallback(n, out)
		return
	case "variable_declarator", "assignment_expression", "augmented_assignment_expression", "update_expression":
		left, right := field("left"), field("right")
		if kind == "variable_declarator" {
			r.queryLoads(field("type"), out)
			left, right = field("name"), field("value")
		}
		if kind == "update_expression" {
			left = field("argument")
		}
		for left != nil && left.Type(r.lang) == "parenthesized_expression" && left.NamedChildCount() == 1 {
			left = left.NamedChild(0)
		}
		if kind == "variable_declarator" && left != nil && left.Type(r.lang) != "identifier" {
			r.walk(right, out)
			r.walk(left, out)
			if k := n.Parent().ChildByFieldName("kind", r.lang); k != nil && k.Text(r.file.Source) == "let" {
				r.patternInitializers(left, out)
			}
			return
		}
		update := r.file.Values.Values[syntax.NodeSpan(n)]
		if left != nil && (left.Type(r.lang) != "identifier" || update.Op == ir.NumericUpdate || update.Op == ir.ChoiceValue) {
			r.walk(left, out)
		}
		// A nullish assignment reads the old value on both paths. Only
		// the fallback evaluates the right operand and commits the store.
		if update.Op == ir.ChoiceValue {
			branch := &ir.FlowBranch{Condition: &ir.BranchCondition{Site: syntax.NodeSpan(n)}}
			*out = append(*out, branch)
			out = &branch.Yes
		}
		r.walk(right, out)
		if v, ok := r.variable(left); ok {
			site := syntax.NodeSpan(left)
			*out = append(*out, r.store(v, site))
			// Immutable aliases already have an initializer in ValueFlow.
			if kind == "variable_declarator" && r.file.Values.Values[site].Op == ir.AliasValue {
				r.initializers[v] = n
			} else if right != nil && (kind == "assignment_expression" || kind == "variable_declarator" || update.Op == ir.ChoiceValue) {
				r.recordWrite(site, right)
				r.objectGuards(v, right, out)
			} else if update.Op == ir.NumericUpdate {
				r.file.Values.RecordWrite(site, syntax.NodeSpan(n), update)
			}
		} else if left != nil && (left.Type(r.lang) == "member_expression" || left.Type(r.lang) == "subscript_expression") {
			if kind != "assignment_expression" && update.Op != ir.ChoiceValue {
				right = nil
			}
			r.memberWrite(left, right, out)
		} else if left != nil && (left.Type(r.lang) == "array_pattern" || left.Type(r.lang) == "object_pattern") {
			r.patternWrites(left, out)
		}
		return
	}
	for i := 0; i < n.NamedChildCount(); i++ {
		r.walk(n.NamedChild(i), out)
	}
	if kind == "call_expression" {
		r.callArguments(n, out)
	}
}

// +spec=A mutable pattern leaf owns a projection at its name token.
// Read it only through the initial store, never as a permanent alias.
// +link=component://docs/analysis.md#解构与剩余绑定
func (r flowReader) patternInitializers(pattern *gts.Node, out *[]ir.FlowAction) {
	flow := r.file.Values
	patternTargets(pattern, r.lang, func(target *gts.Node) {
		v, ok := r.variable(target)
		if !ok {
			return
		}
		site := syntax.NodeSpan(target)
		*out = append(*out, r.store(v, site))
		expr := flow.Values[site]
		switch expr.Op {
		case ir.MemberValue, ir.BindingElement, ir.BindingSuffix, ir.ObjectValue:
			expr.InitializerOnly = true
			flow.RecordWrite(site, site, expr)
		}
	})
}

// Destructuring can replace captured storage in another body. Record
// each target as a write without claiming a source for its projected value.
func (r flowReader) patternWrites(left *gts.Node, out *[]ir.FlowAction) {
	patternTargets(left, r.lang, func(target *gts.Node) {
		if v, ok := r.variable(target); ok {
			*out = append(*out, r.store(v, syntax.NodeSpan(target)))
		} else {
			r.memberWrite(target, nil, out)
		}
	})
}

func (r flowReader) recordWrite(site Span, right *gts.Node) {
	input := syntax.InitializerSite(right, r.lang)
	expr := r.file.Values.Values[input]
	if right.Type(r.lang) == "identifier" {
		expr = ir.ValueExpr{Op: ir.ValueName, Name: right.Text(r.file.Source)}
	}
	if expr.Op != 0 {
		r.file.Values.RecordWrite(site, input, expr)
	}
}

func (r flowReader) captured(v ir.FlowVariable) bool {
	scope := r.file.Lexical.Scopes[v.Scope]
	return r.body.End != 0 && (scope.Start < r.body.Start || scope.End > r.body.End)
}

func (r flowReader) store(v ir.FlowVariable, site Span) ir.FlowAccess {
	if r.captured(v) {
		r.capturedWrites[v] = true
	}
	return ir.FlowAccess{Kind: ir.StoreName, Variable: v, Span: site}
}

// Nullish coalescing and destructuring defaults conditionally evaluate
// the right operand. Neither condition proves truthiness of the left.
func (r flowReader) fallback(n *gts.Node, out *[]ir.FlowAction) {
	r.walk(n.ChildByFieldName("left", r.lang), out)
	r.defaultValue(n, n.ChildByFieldName("right", r.lang), out)
}

func (r flowReader) defaultValue(n, value *gts.Node, out *[]ir.FlowAction) {
	branch := &ir.FlowBranch{Condition: &ir.BranchCondition{Site: syntax.NodeSpan(n)}}
	r.walk(value, &branch.Yes)
	// With only loads, both exits have identical state. Each load
	// sees that same input whenever the fallback is evaluated.
	for _, action := range branch.Yes {
		if access, ok := action.(ir.FlowAccess); !ok || access.Kind != ir.LoadName {
			*out = append(*out, branch)
			return
		}
	}
	*out = append(*out, branch.Yes...)
}

func (r flowReader) split(condition, yes, no *gts.Node, out *[]ir.FlowAction) {
	arms := &ir.FlowBranch{Condition: r.condition(condition)}
	r.walk(yes, &arms.Yes)
	r.walk(no, &arms.No)
	*out = append(*out, arms)
}

func (r flowReader) unwrapCondition(n *gts.Node) (*gts.Node, bool) {
	negate := false
unwrap:
	for n != nil && n.NamedChildCount() == 1 {
		switch n.Type(r.lang) {
		case "parenthesized_expression":
		case "unary_expression":
			if op := n.ChildByFieldName("operator", r.lang); op == nil || op.Text(r.file.Source) != "!" {
				break unwrap
			}
			negate = !negate
		default:
			break unwrap
		}
		n = n.NamedChild(0)
	}
	return n, negate
}

func (r flowReader) condition(n *gts.Node) *ir.BranchCondition {
	c := &ir.BranchCondition{Site: syntax.NodeSpan(n)}
	n, c.Negate = r.unwrapCondition(n)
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
	r.conditionAliases(c.Test)
	return c
}

// +spec=Only inspect unannotated const initializers used by a truth test.
// +why=The initializer already ran at its store. Replaying its actions at
// the branch would move reads and writes across intervening statements.
// +link=component://docs/analysis.md#控制流与类型收窄
func (r flowReader) conditionAliases(test *ir.BranchTest) {
	for test != nil && test.Guard.Kind == ir.Truthiness && test.Guard.Path == "" && test.Guard.Member == "" {
		v := test.Guard.Variable
		decl := r.initializers[v]
		if decl == nil {
			return
		}
		delete(r.initializers, v)
		expr, negate := r.unwrapCondition(decl.ChildByFieldName("value", r.lang))
		test = r.test(expr)
		if test == nil || test.Guard.Operand.End != 0 {
			return
		}
		guard := test.Guard
		guard.Positive = negate == test.Negate
		values := r.file.Values
		if values.ConditionAliases == nil {
			values.ConditionAliases = map[ir.FlowAccess]*ir.Guard{}
		}
		store := ir.FlowAccess{Kind: ir.StoreName, Variable: v, Span: syntax.NodeSpan(decl.ChildByFieldName("name", r.lang))}
		values.ConditionAliases[store] = &guard
	}
}

func (r flowReader) test(n *gts.Node) *ir.BranchTest {
	if n == nil || n.HasError() {
		return nil
	}
	switch n.Type(r.lang) {
	case "call_expression":
		return r.arrayTest(n)
	case "identifier", "subscript_expression":
		return r.receiverTest(n, ir.Predicate{Kind: ir.Truthiness}, false)
	case "member_expression":
		return r.memberTest(n, ir.Predicate{Kind: ir.Truthiness}, false)
	}
	if n.Type(r.lang) != "binary_expression" {
		return nil
	}
	op := n.ChildByFieldName("operator", r.lang)
	if op == nil {
		return nil
	}
	operator := op.Text(r.file.Source)
	switch operator {
	case "in":
		key, ok := literal(n.ChildByFieldName("left", r.lang), r.lang, r.file.Source)
		if !ok || key.Kind != "string" || key.Value == "" {
			return nil
		}
		return r.receiverTest(n.ChildByFieldName("right", r.lang), ir.Predicate{Kind: ir.PropertyPresence, Member: key.Value}, false)
	case "===", "!==", "==", "!=":
		left, right := n.ChildByFieldName("left", r.lang), n.ChildByFieldName("right", r.lang)
		return r.equalityTest(left, right, operator)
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
		if kind := standardInstance(operand.Name); kind != "" && len(r.file.Lexical.LookupIn(operand.Name, operand.Input, ir.ValueSpace)) == 0 {
			operand = ir.ValueExpr{Op: ir.IntrinsicValue, Intrinsic: kind, Layers: []ir.TypeLayer{ir.ClassValueLayer}}
		}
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
			loop.Body = append(loop.Body, r.store(v, syntax.NodeSpan(left)))
		} else if left != nil && left.Type(r.lang) != "identifier" {
			// Lexical patterns create fresh per-iteration bindings. Their
			// defaults can still write through to an enclosing variable.
			r.walk(left, &loop.Body)
			if field("kind") == nil {
				r.patternWrites(left, &loop.Body)
			}
		}
	} else {
		r.walk(field("initializer"), out)
		loop.Condition = r.condition(condition)
		test := r.unparenthesize(condition)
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

func (r flowReader) function(n, body *gts.Node, out *[]ir.FlowAction) {
	if body == nil {
		return
	}
	// A function expression has an evaluation point. Hoisted declarations
	// cannot borrow definitions from the position where they are written.
	parent := r
	r.capture = nil
	switch n.Type(r.lang) {
	case "arrow_function", "function_expression":
		r.capture = func(read ir.FlowAccess) {
			// A nested closure refers to the same outer storage. Stop at
			// the first boundary without a known creation point.
			if parent.captured(read.Variable) {
				if parent.capture != nil {
					parent.capture(read)
				}
				return
			}
			*out = append(*out, read)
		}
	}
	r.body = syntax.NodeSpan(n)
	fn := ir.FlowBody{Actions: r.parameters[r.body]}
	// Parameter defaults execute in the deferred body and can modify an
	// enclosing binding even if the function body never mentions it.
	if params := n.ChildByFieldName("parameters", r.lang); params != nil {
		for i := 0; i < params.NamedChildCount(); i++ {
			param := params.NamedChild(i)
			pattern := param
			if param.Type(r.lang) == "required_parameter" || param.Type(r.lang) == "optional_parameter" {
				r.queryLoads(param.ChildByFieldName("type", r.lang), &fn.Actions)
				pattern = param.ChildByFieldName("pattern", r.lang)
				if value := param.ChildByFieldName("value", r.lang); value != nil {
					r.defaultValue(param, value, &fn.Actions)
				}
			}
			if pattern != nil && pattern.Type(r.lang) != "identifier" {
				r.walk(pattern, &fn.Actions)
			}
		}
	}
	fn.ResultSite, fn.Async = r.resultOwner(n)
	fn.DeclaredResult = n.ChildByFieldName("return_type", r.lang) != nil
	r.collectReturns = fn.ResultSite.End != 0
	if n.Type(r.lang) == "arrow_function" && body.Type(r.lang) != "statement_block" {
		r.returnValue(body, &fn.Actions)
	} else {
		r.walk(body, &fn.Actions)
	}
	r.parameterWrite(fn, body)
	if len(fn.Actions) > 0 {
		*r.program = append(*r.program, fn)
	}
}

func functionModifiers(n *gts.Node, lang *gts.Language) (async, generator bool) {
	for i := 0; i < n.ChildCount(); i++ {
		switch n.Child(i).Type(lang) {
		case "async":
			async = true
		case "*":
			generator = true
		}
	}
	return async, generator
}

// An annotation owns the contract even if its type cannot be resolved.
// Generator calls return iterators, not the value of a return statement.
func (r flowReader) resultOwner(n *gts.Node) (Span, bool) {
	if n.HasError() {
		return Span{}, false
	}
	async, generator := functionModifiers(n, r.lang)
	if generator {
		return Span{}, false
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
		case "variable_declarator":
			name = p.ChildByFieldName("name", r.lang)
		case "pair":
			name = p.ChildByFieldName("key", r.lang)
		default:
			// A standalone function value owns its result at the same
			// expression site used to read its structural signature.
			if r.file.Values.Values[syntax.NodeSpan(n)].Op == ir.FunctionType {
				name = n
			}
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
