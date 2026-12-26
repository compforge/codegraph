package python

import (
	"bytes"
	"strings"

	"github.com/tamnd/gopy/ast"
	"github.com/tamnd/gopy/symtable"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

type Dialect struct {
	stored map[ir.FlowVariable]Span
	sourcePositions

	f                  *Facts
	layout             *ir.ScopeFacts
	blocks             map[any]*symtable.Entry
	scopes             compilerScopes
	namedValues        map[Span]Span
	optionalParameters map[Span]Expression
}

func (d *Dialect) text(s Span) string { return string(d.f.Source[s.Start:s.End]) }

func (d *Dialect) declare(scope, owner int, name, kind string, at, span Span) int {
	q := name
	if owner >= 0 {
		parent := d.f.Declarations[owner]
		q = parent.QualifiedName + "." + name
		if parent.Kind == "class" && kind == "function" {
			kind = "method"
		}
	}
	i := len(d.f.Declarations)
	d.f.Declarations = append(d.f.Declarations, ir.Declaration{Name: name, QualifiedName: q, Kind: kind, NameSpan: at, Span: span, Parent: owner})
	binding := "declaration"
	if kind == "variable" || kind == "field" {
		binding = "local"
	}
	d.layout.Add(ir.Binding{Name: name, NameSite: at, Span: span, Kind: binding, Scope: scope, Target: i})
	return i
}

func decoratorsOf(node ast.Stmt) ast.Seq[ast.Expr] {
	switch n := node.(type) {
	case *ast.FunctionDef:
		return n.DecoratorList
	case *ast.AsyncFunctionDef:
		return n.DecoratorList
	case *ast.ClassDef:
		return n.DecoratorList
	default:
		return nil
	}
}

func (d *Dialect) definition(node ast.Stmt, s *Statement, scope, owner int) []Statement {
	var name string
	var args *ast.Arguments
	var body ast.Seq[ast.Stmt]
	decorators := decoratorsOf(node)
	var bases ast.Seq[ast.Expr]
	var returns ast.Expr
	switch n := node.(type) {
	case *ast.FunctionDef:
		name, args, body, returns = n.Name, n.Args, n.Body, n.Returns
	case *ast.AsyncFunctionDef:
		name, args, body, returns = n.Name, n.Args, n.Body, n.Returns
	case *ast.ClassDef:
		name, body, bases = n.Name, n.Body, n.Bases
	}
	kind, keyword := "function", "def"
	if args == nil {
		kind, keyword = "class", "class"
	}
	s.Kind = kind + "_definition"
	s.End = d.suiteEnd(s.Span)
	start := d.token(s.Span, keyword).End
	s.Name = name
	s.NameSpan = d.token(Span{Start: start, End: s.End}, name)
	idx := d.declare(scope, owner, name, kind, s.NameSpan, s.Span)
	decl := &d.f.Declarations[idx]
	line := s.Line
	if len(decorators) > 0 {
		line = decorators[0].Position().Lineno
	}
	for line--; line > 0; line-- {
		markers, ok := d.markers[line]
		if !ok {
			break
		}
		decl.Comments = append(markers, decl.Comments...)
	}
	first := Span{}
	if len(body) > 0 {
		first = d.span(body[0].Position())
		// The enclosing scope starts at the first nested decorator, even
		// though the nested definition itself starts at def or class.
		if prefix := decoratorsOf(body[0]); len(prefix) > 0 {
			first = d.decoratorSpan(prefix[0])
		}
		if expr, ok := body[0].(*ast.ExprStmt); ok {
			if _, ok := expr.Value.(*ast.Constant); ok {
				first = d.literal(first)
			}
		}
	}
	if len(body) > 0 && first.Start >= s.NameSpan.End && first.Start < s.End {
		header := bytes.TrimSpace(d.f.Source[s.Start:first.Start])
		decl.SignatureSpan = Span{Start: s.Start, End: s.Start + len(header)}
		if len(decorators) > 0 {
			decl.SignatureSpan.Start = d.decoratorSpan(decorators[0]).Start
		}
		if expr, ok := body[0].(*ast.ExprStmt); ok {
			if lit, ok := expr.Value.(*ast.Constant); ok {
				if _, ok := lit.Value.(string); ok && !strings.HasPrefix(strings.ToLower(d.text(first)), "b") {
					at := first
					decl.Documentation = []ir.Documentation{{Text: d.text(at), Span: at}}
				}
			}
		}
	}
	// Decorator expressions execute in the enclosing scope, before defaults.
	var prefix []Statement
	for _, e := range decorators {
		before := len(d.f.References)
		value := d.expression(e, scope, owner, ir.NameUse)
		at := d.decoratorSpan(e)
		if len(d.f.References) > before {
			// Reading a decorator and applying it are distinct source uses.
			r := d.f.References[before]
			r.Kind = pkg.Decorates
			r.Decorated = idx
			r.Span = at
			d.f.References = append(d.f.References, r)
		}
		prefix = append(prefix, Statement{Kind: "expression", Span: at, Value: value, Line: e.Position().Lineno})
	}
	for _, e := range bases {
		b := d.expression(e, scope, idx, pkg.UsesType)
		s.Prelude = append(s.Prelude, b)
		t := ir.TypeRelation{Owner: idx, Name: b.Text, Kind: "extends", Basis: "extends", Span: b.Span, Space: ir.ValueSpace}
		switch {
		case b.Kind == "identifier":
		case b.Kind == "attribute" && len(b.Children) == 1 && b.Children[0].Kind == "identifier":
			t.Module = b.Children[0].Text
			t.Start = max(t.Start, t.End-len(b.Text))
		default:
			t.Blocked = true
			t.Name = d.text(b.Span)
			d.f.Issues = append(d.f.Issues, Issue{Code: "unsupported_type_relation", Message: "dynamic base expression does not identify a class", Subject: "relations", Relation: "extends", Span: b.Span})
		}
		d.f.TypeRelations = append(d.f.TypeRelations, t)
	}
	if class, ok := node.(*ast.ClassDef); ok {
		for _, keyword := range class.Keywords {
			s.Prelude = append(s.Prelude, d.expression(keyword.Value, scope, idx, ir.NameUse))
		}
	}
	region := s.Span
	if first.Start >= s.NameSpan.End && first.Start < s.End {
		region.Start = first.Start
	}
	inner := d.layout.AddScope(region, scope, kind)
	d.scopes[inner] = d.blocks[node]
	if args != nil {
		var receiver *ast.Arg
		if owner >= 0 && d.f.Declarations[owner].Kind == "class" && len(decorators) == 0 {
			if len(args.Posonlyargs) > 0 {
				receiver = args.Posonlyargs[0]
			} else if len(args.Args) > 0 {
				receiver = args.Args[0]
			}
		}
		s.Target.Kind = "parameters"
		d.parameters(args, func(a *ast.Arg, at Span, value ast.Expr) {
			b := ir.Binding{Name: a.Arg, NameSite: at, Span: at, Kind: "parameter", Scope: inner, Target: -1}
			block := d.scopes[inner]
			reassigned := block != nil && block.Symbols[a.Arg]&symtable.DefLocal != 0
			annotation := d.expression(a.Annotation, scope, idx, pkg.UsesType)
			if a.Annotation != nil && a != args.Vararg && a != args.Kwarg {
				// +spec=Only reaching writes can prove the type of a rebound parameter.
				if typ, ok := d.annotation(a.Annotation); ok {
					v := valueFlow(d.f)
					if reassigned {
						v.RecordWrite(at, typ.Input, typ)
					} else {
						v.Values[typ.Input] = typ
						b.Hints = []ir.CallTarget{{Kind: "method", Basis: "receiver_type", ReceiverType: typ.Name, Annotation: typ.Input}}
					}
				} else if block != nil && !reassigned {
					d.recordOptionalParameter(at, a.Annotation, annotation)
				}
			} else if a == receiver && a.Annotation == nil && !reassigned {
				// +spec=An unchanged instance parameter supplies the same type
				// for a bound method read and a call. Resolve the class at its
				// definition, outside the method's local scope.
				// +link=component://docs/languages.md#python
				class := d.f.Declarations[owner]
				valueFlow(d.f).Values[at] = ir.ValueExpr{Op: ir.NamedType, Name: class.Name, Input: class.NameSpan}
				b.Hints = []ir.CallTarget{{Kind: "method", Basis: "lexical_receiver", ReceiverType: class.Name}}
			}
			d.layout.Add(b)
			s.Target.Children = append(s.Target.Children, Expression{Kind: "identifier", Text: a.Arg, Span: at})
			if value != nil {
				s.Prelude = append(s.Prelude, d.expression(value, scope, owner, ir.NameUse))
			}
		})
		d.expression(returns, scope, idx, pkg.UsesType)
		if fn, ok := node.(*ast.FunctionDef); ok && owner < 0 {
			d.recordResult(fn, s.NameSpan)
		}
	}
	s.Body = d.statements(body, inner, idx)
	return prefix
}

// +spec=Positional defaults belong to the last N positional arguments across
// the slash. Keyword-only defaults have one slot per argument, including nil.
// +link=component://docs/languages.md#词法绑定与调用
func (d *Dialect) parameters(args *ast.Arguments, visit func(*ast.Arg, Span, ast.Expr)) {
	add := func(arg *ast.Arg, value ast.Expr) {
		if arg == nil {
			return
		}
		at := d.span(arg.Pos)
		at.End = min(at.End, at.Start+len(arg.Arg))
		visit(arg, at, value)
	}
	i := len(args.Defaults) - len(args.Posonlyargs) - len(args.Args)
	for _, group := range []ast.Seq[*ast.Arg]{args.Posonlyargs, args.Args} {
		for _, arg := range group {
			var value ast.Expr
			if i >= 0 {
				value = args.Defaults[i]
			}
			add(arg, value)
			i++
		}
	}
	add(args.Vararg, nil)
	for i, arg := range args.Kwonlyargs {
		add(arg, args.KwDefaults[i])
	}
	add(args.Kwarg, nil)
}

func (d *Dialect) imports(s *Statement, items ast.Seq[*ast.Alias], module *string, level *int) {
	s.Kind = "import_statement"
	for _, a := range items {
		i := ir.Import{Path: a.Name, Span: s.Span, Binding: a.Name}
		local, _, _ := strings.Cut(a.Name, ".")
		if level != nil {
			i.Relative = *level
		}
		if module != nil || i.Relative > 0 {
			s.Kind = "import_from_statement"
			local = a.Name
			i.From = strings.Repeat(".", i.Relative)
			if module != nil {
				i.From = *module
				i.Path = i.From + "." + a.Name
			}
			if a.Name == "*" {
				i.Form = ir.FormWildcard
			} else {
				i.Names = []string{a.Name}
			}
		}
		item := d.span(a.Pos)
		at := d.token(item, local)
		if a.Asname != nil {
			i.Alias = *a.Asname
			local = i.Alias
			at = Span{Start: max(item.Start, item.End-len(local)), End: item.End}
		}
		if i.Form != ir.FormWildcard {
			b := ir.ImportBinding{Local: local, Span: s.Span, ItemSpan: item, NameSpan: at}
			if i.From == "" {
				b.Form = ir.FormNamespace
			} else {
				b.Form, b.Name = ir.FormNamed, a.Name
			}
			i.Bindings = []ir.ImportBinding{b}
		}
		s.Imports = append(s.Imports, i)
		d.f.Imports = append(d.f.Imports, i)
	}
}

func (d *Dialect) statements(nodes ast.Seq[ast.Stmt], scope, owner int) []Statement {
	out := make([]Statement, 0, len(nodes))
	expr := func(e ast.Expr) Expression { return d.expression(e, scope, owner, ir.NameUse) }
	block := func(body ast.Seq[ast.Stmt]) []Statement { return d.statements(body, scope, owner) }
	for _, node := range nodes {
		s := Statement{Span: d.span(node.Position()), Line: node.Position().Lineno}
		switch n := node.(type) {
		case *ast.FunctionDef, *ast.AsyncFunctionDef, *ast.ClassDef:
			out = append(out, d.definition(node, &s, scope, owner)...)
		case *ast.Import:
			d.imports(&s, n.Names, nil, nil)
		case *ast.ImportFrom:
			d.imports(&s, n.Names, n.Module, n.Level)
		case *ast.Global:
			for _, name := range n.Names {
				d.layout.Add(ir.Binding{Name: name, Kind: "global_statement", Scope: scope, Span: s.Span, NameSite: d.token(s.Span, name), Target: -1})
			}
		case *ast.Nonlocal:
			for _, name := range n.Names {
				d.layout.Add(ir.Binding{Name: name, Kind: "nonlocal_statement", Scope: scope, Span: s.Span, NameSite: d.token(s.Span, name), Target: -1})
			}
		case *ast.Assign:
			s.Kind = "assignment"
			s.Value = expr(n.Value)
			for _, t := range n.Targets {
				target := d.store(t, scope, owner, s.Span)
				s.Target = addTarget(s.Target, target)
				d.assignment(target, s.Value)
			}
		case *ast.AnnAssign:
			s.Kind = "assignment"
			s.Value = expr(n.Value)
			s.Target = d.store(n.Target, scope, owner, s.Span)
			d.assignment(s.Target, s.Value)
			d.expression(n.Annotation, scope, owner, pkg.UsesType)
		case *ast.Delete:
			s.Kind = "delete_statement"
			for _, target := range n.Targets {
				s.Target = addTarget(s.Target, d.expression(target, scope, owner, pkg.Writes))
			}
		case *ast.AugAssign:
			s.Kind = "augmented_assignment"
			s.Target = d.expression(n.Target, scope, owner, ir.ReadWriteUse)
			s.Value = expr(n.Value)
		case *ast.If:
			s.Kind = "if"
			s.Value = expr(n.Test)
			s.Body = block(n.Body)
			s.Else = block(n.Orelse)
		case *ast.While:
			s.Kind = "while_statement"
			s.Value = expr(n.Test)
			s.Body = block(n.Body)
			s.Else = block(n.Orelse)
		case *ast.For, *ast.AsyncFor:
			loop, ok := node.(*ast.For)
			if !ok {
				loop = (*ast.For)(node.(*ast.AsyncFor))
			}
			s.Kind = "for_statement"
			s.Value = expr(loop.Iter)
			s.Target = expr(loop.Target)
			s.Body = block(loop.Body)
			s.Else = block(loop.Orelse)
		case *ast.With, *ast.AsyncWith:
			with, ok := node.(*ast.With)
			if !ok {
				with = (*ast.With)(node.(*ast.AsyncWith))
			}
			s.Kind = "with_statement"
			for _, item := range with.Items {
				value := expr(item.ContextExpr)
				entry := Expression{Kind: "with_item", Span: value.Span, Children: []Expression{value}}
				if item.OptionalVars != nil {
					target := expr(item.OptionalVars)
					entry.End = target.End
					entry.Children = append(entry.Children, target)
				}
				s.Prelude = append(s.Prelude, entry)
			}
			s.Body = block(with.Body)
		case *ast.Match:
			s.Kind = "match_statement"
			s.Value = expr(n.Subject)
			for _, arm := range n.Cases {
				c := Statement{Kind: "case_clause", Span: d.span(arm.Pattern.Position()), Line: arm.Pattern.Position().Lineno}
				d.pattern(&c, arm.Pattern, scope, owner, map[string]bool{})
				c.Value = expr(arm.Guard)
				c.Body = block(arm.Body)
				s.Body = append(s.Body, c)
			}
		case *ast.Try, *ast.TryStar:
			// Both SDK nodes have identical suites. Only except* can
			// continue matching subgroups after an earlier handler ran.
			suite, ordinary := node.(*ast.Try)
			clause := "except_clause"
			if !ordinary {
				suite = (*ast.Try)(node.(*ast.TryStar))
				clause = "except_group_clause"
			}
			s.Kind = "try_statement"
			s.Body = []Statement{{Kind: "block", Body: block(suite.Body)}}
			for _, h := range suite.Handlers {
				handler := h.(*ast.ExceptHandler)
				c := Statement{Kind: clause, Span: d.span(handler.Pos), Value: expr(handler.Type)}
				if handler.Name != nil {
					name := *handler.Name
					at := d.token(Span{Start: c.Value.End, End: c.End}, name)
					c.Target = Expression{Kind: "identifier", Text: name, Span: at}
					d.storeLocal(name, at, scope, owner)
				}
				c.Body = block(handler.Body)
				s.Body = append(s.Body, c)
			}
			if len(suite.Orelse) > 0 {
				s.Body = append(s.Body, Statement{Kind: "else_clause", Body: block(suite.Orelse)})
			}
			if len(suite.Finalbody) > 0 {
				s.Body = append(s.Body, Statement{Kind: "finally_clause", Body: block(suite.Finalbody)})
			}
		case *ast.Return:
			s.Kind = "return_statement"
			s.Value = expr(n.Value)
		case *ast.Raise:
			s.Kind = "raise_statement"
			s.Value = expr(n.Exc)
			if n.Cause != nil {
				s.Prelude = append(s.Prelude, expr(n.Cause))
			}
		case *ast.ExprStmt:
			s.Kind = "expression"
			s.Value = expr(n.Value)
			if s.Value.Kind == "call" {
				s.Kind = "call"
			}
		case *ast.Break:
			s.Kind = "break_statement"
		case *ast.Continue:
			s.Kind = "continue_statement"
		case *ast.Assert:
			s.Kind = "assert_statement"
			s.Value = expr(n.Test)
			if n.Msg != nil {
				s.Prelude = []Expression{expr(n.Msg)}
			}
		case *ast.Pass:
			continue
		default:
			s.Kind = "opaque"
			for _, child := range ast.IterChildNodes(node) {
				switch v := child.(type) {
				case ast.Expr:
					expr(v)
				case ast.Stmt:
					s.Body = append(s.Body, block(ast.Seq[ast.Stmt]{v})...)
				}
			}
		}
		out = append(out, s)
	}
	return out
}

// Gopy exposes the binding names of as, star and rest patterns separately
// from value operands. Only the latter are reads.
func (d *Dialect) pattern(c *Statement, p ast.Pattern, scope, owner int, seen map[string]bool) {
	region := d.span(p.Position())
	for _, child := range ast.IterChildNodes(p) {
		switch v := child.(type) {
		case ast.Expr:
			c.Prelude = append(c.Prelude, d.expression(v, scope, owner, ir.NameUse))
			region.Start = max(region.Start, d.span(v.Position()).End)
		case ast.Pattern:
			d.pattern(c, v, scope, owner, seen)
			region.Start = max(region.Start, d.span(v.Position()).End)
		}
	}
	var name *string
	switch v := p.(type) {
	case *ast.MatchAs:
		name = v.Name
	case *ast.MatchStar:
		name = v.Name
	case *ast.MatchMapping:
		name = v.Rest
	}
	// All alternatives in an OR pattern bind the same storage. Use
	// the first binding site while retaining reads from each alternative.
	if name == nil || seen[*name] {
		return
	}
	at := d.token(region, *name)
	if at.End == 0 {
		return
	}
	seen[*name] = true
	d.storeLocal(*name, at, scope, owner)
	c.Target.Kind = "tuple"
	c.Target.Children = append(c.Target.Children, Expression{Kind: "identifier", Text: *name, Span: at})
}

func addTarget(target, next Expression) Expression {
	if target.End == 0 {
		return next
	}
	if target.Kind != "targets" {
		target = Expression{Kind: "targets", Span: target.Span, Children: []Expression{target}}
	}
	target.End = next.End
	target.Children = append(target.Children, next)
	return target
}

// Gopy classifies each name once per block. Mixed forms of assignment
// update that same storage, including a cell read by a nested function.
// +case=component://tests/semantics/python_sdk_flow_test.go
func (d *Dialect) firstStore(name string, at Span, scope, owner int) bool {
	if d.stored == nil {
		d.stored = map[ir.FlowVariable]Span{}
	}
	slot := ir.FlowVariable{Name: name, Scope: scope}
	_, existing := d.stored[slot]
	if block := d.scopes[scope]; block != nil {
		category := block.GetScope(name)
		existing = existing || category == symtable.GlobalExplicit || category == symtable.Free || block.Symbols[name]&symtable.DefParam != 0
	}
	if existing {
		d.reference(name, at, owner, pkg.Writes)
		return false
	}
	d.stored[slot] = at
	return true
}

func (d *Dialect) reference(name string, site Span, owner int, kind pkg.RelationKind) {
	d.f.References = append(d.f.References, ir.Reference{Name: name, Kind: kind, Span: site, Owner: owner})
}

func (d *Dialect) storeLocal(name string, at Span, scope, owner int) {
	// A module or class may still declare a variable or field later.
	if d.layout.Scopes[scope].Kind != "function" || d.firstStore(name, at, scope, owner) {
		d.layout.Add(ir.Binding{Name: name, NameSite: at, Span: at, Kind: "local", Scope: scope, Target: -1})
	}
}

func (d *Dialect) store(node ast.Expr, scope, owner int, span Span) Expression {
	if n, ok := node.(*ast.Name); ok {
		at := d.span(n.Pos)
		if !d.firstStore(n.Id, at, scope, owner) {
			return Expression{Kind: "identifier", Text: n.Id, Span: at}
		}
		// +spec=Ordinary function locals are lexical storage. A closure
		// can promote the storage without taking ownership of its initializer.
		// +case=component://tests/semantics/python_capture_parent_test.go
		if d.layout.Scopes[scope].Kind == "function" {
			d.layout.Add(ir.Binding{Name: n.Id, NameSite: at, Span: span, Kind: "local", Scope: scope, Target: -1})
			return Expression{Kind: "identifier", Text: n.Id, Span: at}
		}
		kind := "variable"
		if owner >= 0 && d.f.Declarations[owner].Kind == "class" {
			kind = "field"
		}
		d.declare(scope, owner, n.Id, kind, at, span)
		return Expression{Kind: "identifier", Text: n.Id, Span: at}
	}
	// Each unpacked target has its own source identity. Do not attribute
	// the entire right-hand side to any individual slot.
	target := Expression{Span: d.span(node.Position())}
	var items ast.Seq[ast.Expr]
	switch n := node.(type) {
	case *ast.Tuple:
		target.Kind, items = "tuple", n.Elts
	case *ast.List:
		target.Kind, items = "list", n.Elts
	case *ast.Starred:
		target.Kind, items = "list_splat", ast.Seq[ast.Expr]{n.Value}
	default:
		return d.expression(node, scope, owner, pkg.Writes)
	}
	for _, item := range items {
		target.Children = append(target.Children, d.store(item, scope, owner, d.span(item.Position())))
	}
	return target
}

func (d *Dialect) expression(node ast.Expr, scope, owner int, kind pkg.RelationKind) Expression {
	if node == nil {
		return Expression{}
	}
	e := Expression{Span: d.span(node.Position())}
	switch n := node.(type) {
	case *ast.Name:
		e.Kind, e.Text = "identifier", n.Id
		if n.Ctx == ast.Store && kind != ir.ReadWriteUse {
			d.storeLocal(n.Id, e.Span, scope, owner)
			return e
		}
		d.reference(n.Id, e.Span, owner, kind)
		return e
	case *ast.Attribute:
		e.Kind, e.Text = "attribute", n.Attr
		receiver := d.memberReceiver(n.Value, &e.Span)
		if root, ok := n.Value.(*ast.Name); ok {
			valueFlow(d.f).Values[receiver] = ir.ValueExpr{Op: ir.ValueName, Name: root.Id}
		}
		at := Span{Start: max(e.Start, e.End-len(n.Attr)), End: e.End}
		d.f.MemberReceivers[at] = receiver
		if n.Ctx == ast.Store && kind != ir.ReadWriteUse {
			kind = pkg.Writes
		}
		d.f.References = append(d.f.References, ir.Reference{Name: n.Attr, Kind: kind, Span: at, Owner: owner, Receiver: d.text(receiver), Member: true})
		kind = ir.NameUse
	case *ast.Call:
		e.Kind = "call"
		at := d.span(n.Func.Position())
		c := ir.Call{NameSpan: at}
		switch fn := n.Func.(type) {
		case *ast.Name:
			c.Name = fn.Id
		case *ast.Attribute:
			c.Name = fn.Attr
			c.NameSpan.Start = max(at.Start, at.End-len(fn.Attr))
			c.Receiver = d.text(d.memberReceiver(fn.Value, &e.Span))
			if _, simple := fn.Value.(*ast.Name); !simple {
				c.Targets = []ir.CallTarget{{Kind: "method", Name: c.Name, Basis: "receiver_binding"}}
			}
		default:
			c.Blocked = true
			c.CalleeExpression = at
		}
		c.Span = e.Span
		d.f.Calls = append(d.f.Calls, c)
		if fn, ok := n.Func.(*ast.Name); ok {
			valueFlow(d.f).Values[at] = ir.ValueExpr{Op: ir.ValueName, Name: fn.Id}
		}
	case *ast.NamedExpr:
		if id, ok := n.Target.(*ast.Name); ok {
			at := d.span(id.Pos)
			storage := namedScope(d.layout.Scopes, scope)
			first := d.layout.Scopes[storage].Kind != "function" || d.firstStore(id.Id, at, storage, owner)
			if first {
				d.layout.Add(ir.Binding{Name: id.Id, NameSite: at, Span: e.Span, Kind: "named_expression", Scope: scope, Target: -1})
			}
			e.Kind = "named_expression"
			target := Expression{Kind: "identifier", Span: at, Text: id.Id}
			value := d.expression(n.Value, scope, owner, kind)
			e.Children = []Expression{target, value}
			if scope == storage {
				d.assignment(target, value)
			} else if first && value.Kind == "identifier" {
				d.namedValues[at] = value.Span
			}
			return e
		}
	case *ast.Starred:
		e.Kind = "list_splat"
	case *ast.Subscript:
		e.Kind = "subscript"
		if kind == pkg.Writes || kind == ir.ReadWriteUse {
			kind = ir.NameUse
		}
	case *ast.Tuple:
		e.Kind = "tuple"
	case *ast.List:
		e.Kind = "list"
	case *ast.Constant:
		e.Span = d.literal(e.Span)
		e.Kind = "integer"
		switch v := n.Value.(type) {
		case nil:
			e.Kind = "none"
		case string:
			if strings.ContainsAny(d.text(e.Span), "\r\n") {
				e.Kind = "unknown"
			} else {
				e.Kind, e.Text = "string", v
			}
			return e
		case bool:
			e.Kind = "false"
			if v {
				e.Kind = "true"
			}
		}
		e.Text = d.text(e.Span)
	case *ast.BinOp:
		switch n.Op {
		case ast.Div:
			e.Kind, e.Text = "binary_operator", "/"
		case ast.Add:
			e.Kind, e.Text = "binary_operator", "+"
		}
	case *ast.Compare:
		if len(n.Ops) == 1 {
			switch n.Ops[0] {
			case ast.Is:
				e.Kind = "is"
			case ast.IsNot:
				e.Kind = "is_not"
			}
		}
	case *ast.BoolOp:
		e.Kind = "boolean_operator"
		e.Text = "and"
		if n.Op == ast.Or {
			e.Text = "or"
		}
	case *ast.UnaryOp:
		if n.Op == ast.Not {
			e.Kind = "not_operator"
		}
	case *ast.IfExp:
		e.Kind = "conditional_expression"
		for _, v := range []ast.Expr{n.Body, n.Test, n.Orelse} {
			e.Children = append(e.Children, d.expression(v, scope, owner, kind))
		}
		return e
	case *ast.Lambda:
		e.Kind = "lambda"
		inner := d.layout.AddScope(d.span(n.Body.Position()), scope, "function")
		d.scopes[inner] = d.blocks[node]
		params := Expression{Kind: "lambda_parameters"}
		d.parameters(n.Args, func(a *ast.Arg, at Span, value ast.Expr) {
			d.layout.Add(ir.Binding{Name: a.Arg, NameSite: at, Span: at, Kind: "parameter", Scope: inner, Target: -1})
			p := Expression{Kind: "identifier", Text: a.Arg, Span: at}
			if value != nil {
				v := d.expression(value, scope, owner, ir.NameUse)
				p = Expression{Kind: "default_parameter", Span: Span{Start: at.Start, End: v.End}, Children: []Expression{p, v}}
			}
			params.Children = append(params.Children, p)
		})
		before := len(d.f.Calls)
		e.Children = []Expression{params, d.expression(n.Body, inner, owner, kind)}
		for i := before; i < len(d.f.Calls); i++ {
			d.f.Calls[i].Blocked = true
		}
		return e
	case *ast.GeneratorExp:
		return d.comprehension(node, scope, owner, n.Generators, n.Elt)
	case *ast.ListComp:
		return d.comprehension(node, scope, owner, n.Generators, n.Elt)
	case *ast.SetComp:
		return d.comprehension(node, scope, owner, n.Generators, n.Elt)
	case *ast.DictComp:
		return d.comprehension(node, scope, owner, n.Generators, n.Key, n.Value)
	}
	for _, child := range ast.IterChildNodes(node) {
		switch v := child.(type) {
		case ast.Expr:
			e.Children = append(e.Children, d.expression(v, scope, owner, kind))
		case *ast.Keyword:
			e.Children = append(e.Children, d.expression(v.Value, scope, owner, kind))
		}
	}
	return e
}

// +spec=Only the first iterable executes in the enclosing block. Its own
// nested functions and comprehensions must also have that block as parent.
// +link=component://docs/languages.md#词法绑定与调用
func (d *Dialect) comprehension(node ast.Expr, outer, owner int, loops ast.Seq[*ast.Comprehension], results ...ast.Expr) Expression {
	e := Expression{Kind: "comprehension", Span: d.span(node.Position())}
	if _, ok := node.(*ast.GeneratorExp); ok {
		e.Kind = "generator"
	}
	inner := d.layout.AddScope(e.Span, outer, e.Kind)
	d.scopes[inner] = d.blocks[node]
	for i, loop := range loops {
		scope := inner
		if i == 0 {
			d.layout.Scopes[inner].OuterExpression = d.span(loop.Iter.Position())
			scope = outer
		}
		iter := d.expression(loop.Iter, scope, owner, ir.NameUse)
		target := d.expression(loop.Target, inner, owner, ir.NameUse)
		clause := Expression{Kind: "for_in_clause", Span: Span{Start: target.Start, End: iter.End}, Children: []Expression{target, iter}}
		for _, cond := range loop.Ifs {
			clause.Children = append(clause.Children, d.expression(cond, inner, owner, ir.NameUse))
		}
		e.Children = append(e.Children, clause)
	}
	for _, result := range results {
		e.Children = append(e.Children, d.expression(result, inner, owner, ir.NameUse))
	}
	return e
}
