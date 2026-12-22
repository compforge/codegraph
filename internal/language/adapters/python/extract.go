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
	stored map[int]map[string]bool
	sourcePositions

	f           *Facts
	layout      *ir.ScopeFacts
	blocks      map[any]*symtable.Entry
	scopes      compilerScopes
	namedValues map[Span]Span
}

func (d *Dialect) text(s Span) string { return string(d.f.Source[s.Start:s.End]) }

func (d *Dialect) token(s Span, name string) Span {
	i := bytes.Index(d.f.Source[s.Start:s.End], []byte(name))
	if i < 0 {
		return Span{}
	}
	return Span{Start: s.Start + i, End: s.Start + i + len(name)}
}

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
			r := &d.f.References[before]
			r.Kind = pkg.Decorates
			r.Decorated = idx
			r.Span = at
		}
		prefix = append(prefix, Statement{Kind: "expression", Span: at, Value: value, Line: e.Position().Lineno})
	}
	for _, e := range bases {
		b := d.expression(e, scope, idx, pkg.UsesType)
		t := ir.TypeRelation{Owner: idx, Name: b.Text, Kind: "extends", Basis: "extends", Span: b.Span, Space: ir.ValueSpace}
		switch {
		case b.Kind == "identifier":
		case b.Kind == "attribute" && len(b.Children) == 1 && b.Children[0].Kind == "identifier":
			t.Module = b.Children[0].Text
			t.Start = max(t.Start, t.End-len(b.Text))
		default:
			t.Blocked = true
			t.Name = d.text(b.Span)
		}
		d.f.TypeRelations = append(d.f.TypeRelations, t)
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
		for _, node := range ast.IterChildNodes(args) {
			switch a := node.(type) {
			case *ast.Arg:
				if a == nil {
					continue
				}
				at := d.span(a.Pos)
				at.End = min(at.End, at.Start+len(a.Arg))
				b := ir.Binding{Name: a.Arg, NameSite: at, Span: at, Kind: "parameter", Scope: inner, Target: -1}
				if a.Annotation != nil && a != args.Vararg && a != args.Kwarg {
					if hint, ok := d.annotation(a.Annotation); ok {
						b.Hints = []ir.CallTarget{hint}
					}
				} else if a.Annotation == nil && a == receiver {
					b.Hints = []ir.CallTarget{{Kind: "method", Basis: "lexical_receiver", ReceiverType: d.f.Declarations[owner].Name}}
				}
				d.layout.Add(b)
				s.Target.Children = append(s.Target.Children, Expression{Kind: "identifier", Text: a.Arg, Span: at})
				d.expression(a.Annotation, scope, idx, pkg.UsesType)
			case ast.Expr:
				s.Prelude = append(s.Prelude, d.expression(a, scope, owner, ir.NameUse))
			}
		}
		d.expression(returns, scope, idx, pkg.UsesType)
	}
	s.Body = d.statements(body, inner, idx)
	return prefix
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
			if a.Name != "*" {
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
		if local != "*" {
			b := ir.ImportBinding{Local: local, Namespace: i.From == "", Span: s.Span, ItemSpan: item, NameSpan: at}
			if !b.Namespace {
				b.Name = a.Name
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
				s.Target = d.store(t, scope, owner, s.Span)
				if len(n.Targets) == 1 {
					d.assignment(s.Target, s.Value)
				}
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
				s.Target = d.expression(target, scope, owner, pkg.Writes)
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
		case *ast.For:
			s.Kind = "for_statement"
			s.Value = expr(n.Iter)
			s.Target = expr(n.Target)
			s.Body = block(n.Body)
			s.Else = block(n.Orelse)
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
					at := d.token(c.Span, name)
					c.Target = Expression{Kind: "identifier", Text: name, Span: at}
					d.layout.Add(ir.Binding{Name: name, NameSite: at, Span: at, Scope: scope, Kind: "local", Target: -1})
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
		case *ast.Pass:
			continue
		default:
			s.Kind = "opaque"
			for _, child := range ast.IterChildNodes(node) {
				switch v := child.(type) {
				case ast.Expr:
					expr(v)
				case *ast.MatchCase:
					// The symbol table owns pattern captures. Preserve reads
					// and calls without assuming an arm always executes.
					expr(v.Guard)
					s.Body = append(s.Body, block(v.Body)...)
				case ast.Stmt:
					s.Body = append(s.Body, block(ast.Seq[ast.Stmt]{v})...)
				}
			}
		}
		out = append(out, s)
	}
	return out
}

func (d *Dialect) store(node ast.Expr, scope, owner int, span Span) Expression {
	if n, ok := node.(*ast.Name); ok {
		at := d.span(n.Pos)
		if d.stored == nil {
			d.stored = map[int]map[string]bool{}
		}
		if d.stored[scope] == nil {
			d.stored[scope] = map[string]bool{}
		}
		block := d.scopes[scope]
		if d.stored[scope][n.Id] || block != nil && (block.GetScope(n.Id) == symtable.GlobalExplicit || block.GetScope(n.Id) == symtable.Free) {
			d.f.References = append(d.f.References, ir.Reference{Name: n.Id, Kind: pkg.Writes, Span: at, Owner: owner})
			return Expression{Kind: "identifier", Text: n.Id, Span: at}
		}
		d.stored[scope][n.Id] = true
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
			d.layout.Add(ir.Binding{Name: n.Id, NameSite: e.Span, Span: e.Span, Kind: "local", Scope: scope, Target: -1})
			return e
		}
		d.f.References = append(d.f.References, ir.Reference{Kind: kind, Span: e.Span, Name: n.Id, Owner: owner})
		return e
	case *ast.Attribute:
		e.Kind, e.Text = "attribute", n.Attr
		receiver := d.span(n.Value.Position())
		if root, ok := n.Value.(*ast.Name); ok {
			valueFlow(d.f).Values[receiver] = ir.ValueExpr{Op: ir.ValueName, Name: root.Id}
		}
		at := Span{Start: max(e.Start, e.End-len(n.Attr)), End: e.End}
		d.f.MemberReceivers[at] = receiver
		if n.Ctx == ast.Store {
			kind = pkg.Writes
		}
		d.f.References = append(d.f.References, ir.Reference{Name: n.Attr, Kind: kind, Span: at, Owner: owner, Receiver: d.text(receiver), Member: true})
		kind = ir.NameUse
	case *ast.Call:
		e.Kind = "call"
		at := d.span(n.Func.Position())
		c := ir.Call{Span: e.Span, NameSpan: at}
		switch fn := n.Func.(type) {
		case *ast.Name:
			c.Name = fn.Id
		case *ast.Attribute:
			c.Name = fn.Attr
			c.NameSpan.Start = max(at.Start, at.End-len(fn.Attr))
			c.Receiver = d.text(d.span(fn.Value.Position()))
			if _, simple := fn.Value.(*ast.Name); !simple {
				c.Targets = []ir.CallTarget{{Kind: "method", Name: c.Name, Basis: "receiver_binding"}}
			}
		default:
			c.Blocked = true
			c.CalleeExpression = at
		}
		d.f.Calls = append(d.f.Calls, c)
		if fn, ok := n.Func.(*ast.Name); ok {
			valueFlow(d.f).Values[at] = ir.ValueExpr{Op: ir.ValueName, Name: fn.Id}
		}
	case *ast.NamedExpr:
		if id, ok := n.Target.(*ast.Name); ok {
			at := d.span(id.Pos)
			d.layout.Add(ir.Binding{Name: id.Id, NameSite: at, Span: e.Span, Kind: "named_expression", Scope: scope, Target: -1})
			if _, ok := n.Value.(*ast.Name); ok {
				d.namedValues[at] = d.span(n.Value.Position())
			}
			e.Kind = "named_expression"
			e.Children = []Expression{{Kind: "identifier", Span: at, Text: id.Id}, d.expression(n.Value, scope, owner, kind)}
			return e
		}
	case *ast.Starred:
		e.Kind = "list_splat"
	case *ast.Subscript:
		e.Kind = "subscript"
	case *ast.Tuple:
		e.Kind = "tuple"
	case *ast.List:
		e.Kind = "list"
	case *ast.Constant:
		e.Span = d.literal(e.Span)
		e.Kind = "integer"
		switch v := n.Value.(type) {
		case string:
			e.Kind = "string"
			if strings.ContainsAny(d.text(e.Span), "\r\n") {
				e.Kind = "unknown"
			}
		case bool:
			e.Kind = "false"
			if v {
				e.Kind = "true"
			}
		}
		if e.Kind != "unknown" {
			e.Text = d.text(e.Span)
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
		scope = d.layout.AddScope(d.span(n.Body.Position()), scope, "function")
		d.scopes[scope] = d.blocks[node]
		for _, node := range ast.IterChildNodes(n.Args) {
			if v, ok := node.(ast.Expr); ok {
				d.expression(v, d.layout.Scopes[scope].Parent, owner, ir.NameUse)
			}
			if arg, ok := node.(*ast.Arg); ok && arg != nil {
				at := d.span(arg.Pos)
				d.layout.Add(ir.Binding{Name: arg.Arg, NameSite: at, Span: at, Kind: "parameter", Scope: scope, Target: -1})
			}
		}

		before := len(d.f.Calls)
		e.Children = []Expression{d.expression(n.Body, scope, owner, kind)}
		for i := before; i < len(d.f.Calls); i++ {
			d.f.Calls[i].Blocked = true
		}
		return e
	case *ast.GeneratorExp, *ast.ListComp, *ast.SetComp, *ast.DictComp:
		e.Kind = "comprehension"
		if _, ok := node.(*ast.GeneratorExp); ok {
			e.Kind = "generator"
		}
		outer := scope
		scope = d.layout.AddScope(e.Span, outer, e.Kind)
		for _, child := range ast.IterChildNodes(node) {
			if comp, ok := child.(*ast.Comprehension); ok {
				d.layout.Scopes[scope].OuterExpression = d.span(comp.Iter.Position())
				break
			}
		}
	}
	for _, child := range ast.IterChildNodes(node) {
		switch v := child.(type) {
		case ast.Expr:
			e.Children = append(e.Children, d.expression(v, scope, owner, kind))
		case *ast.Keyword:
			e.Children = append(e.Children, d.expression(v.Value, scope, owner, kind))
		case *ast.Comprehension:
			d.expression(v.Target, scope, owner, kind)
			d.expression(v.Iter, scope, owner, kind)
			for _, cond := range v.Ifs {
				d.expression(cond, scope, owner, kind)
			}
		}
	}
	return e
}
