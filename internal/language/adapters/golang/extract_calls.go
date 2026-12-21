package golang

import (
	"go/ast"
	"go/token"

	canopy "m31labs.dev/canopy/pkg/facts"

	"github.com/compforge/codegraph/internal/frontend/syntax"
	"github.com/compforge/codegraph/internal/ir"
)

// A bracket on a known value selects an element. Only a name or a
// package-qualified name can denote an instantiated Go function or type.
func goTypeApplication(expr ast.Expr) (ast.Expr, []ast.Expr) {
	var base ast.Expr
	var args []ast.Expr
	switch x := ast.Unparen(expr).(type) {
	case *ast.IndexExpr:
		// An explicit value index rules out instantiation even if the
		// container is declared in a different file.
		switch index := ast.Unparen(x.Index).(type) {
		case *ast.BasicLit:
			return expr, nil
		case *ast.Ident:
			if index.Obj != nil && index.Obj.Kind != ast.Typ {
				return expr, nil
			}
		}
		base, args = x.X, []ast.Expr{x.Index}
	case *ast.IndexListExpr:
		base, args = x.X, x.Indices
	default:
		return expr, nil
	}
	switch x := base.(type) {
	case *ast.Ident:
		if x.Obj == nil || x.Obj.Kind == ast.Fun || x.Obj.Kind == ast.Typ {
			return base, args
		}
	case *ast.SelectorExpr:
		if pkg, ok := x.X.(*ast.Ident); ok && pkg.Obj == nil {
			return base, args
		}
	}
	return expr, nil
}

func goTypeHint(e ast.Expr) (string, string) {
	switch e := e.(type) {
	case *ast.Ident:
		return e.Name, ""
	case *ast.SelectorExpr:
		if module, ok := e.X.(*ast.Ident); ok {
			return e.Sel.Name, module.Name
		}
	case *ast.StarExpr:
		return goTypeHint(e.X)
	case *ast.ParenExpr:
		return goTypeHint(e.X)
	case *ast.UnaryExpr:
		return goTypeHint(e.X)
	case *ast.CompositeLit:
		return goTypeHint(e.Type)
	case *ast.IndexExpr:
		return goTypeHint(e.X)
	case *ast.IndexListExpr:
		return goTypeHint(e.X)
	case *ast.CallExpr:
		if id, ok := e.Fun.(*ast.Ident); ok && id.Name == "new" && len(e.Args) == 1 {
			return goTypeHint(e.Args[0])
		}
	}
	return "", ""
}

// Keep type syntax distinct from value syntax: T[K] may instantiate a type,
// while values[K] selects an element. Range variables are explicit projections.
type goBindings struct {
	imports   []Import
	fset      *token.FileSet
	values    map[*ast.Object][]goAssignment
	guards    map[*ast.Object]*ast.TypeSwitchStmt
	sources   map[*ast.Object]ast.Expr // memoized stable initializers
	selectors map[*ast.Object][]Span
	unstable  map[*ast.Object]bool // storage can change independently of its initializer
}

type goAssignment struct {
	Expr   ast.Expr
	Result int
}

type goTypeExpression struct {
	Expr       ast.Expr
	IsType     bool
	Projection string
	Result     int
}

func goObjectTypeExpressions(id *ast.Ident, assignments goBindings, seen map[*ast.Object]bool) []goTypeExpression {
	if id.Obj == nil || seen[id.Obj] {
		return nil
	}
	// go/parser shares one guard object across the switch. Go gives each
	// clause its own binding, so even assignments cannot flow between cases.
	if sw := assignments.guards[id.Obj]; sw != nil {
		for _, stmt := range sw.Body.List {
			clause := stmt.(*ast.CaseClause)
			if id.Pos() <= clause.Colon || id.Pos() >= clause.End() || len(clause.List) != 1 {
				continue
			}
			typ := clause.List[0]
			if name, ok := typ.(*ast.Ident); ok && name.Name == "nil" {
				return nil
			}
			return []goTypeExpression{{Expr: typ, IsType: true}}
		}
		return nil
	}
	seen[id.Obj] = true
	defer delete(seen, id.Obj)
	var types []goTypeExpression
	add := func(e ast.Expr, isType bool, result int) {
		if alias, ok := e.(*ast.Ident); ok && alias.Obj != nil {
			types = append(types, goObjectTypeExpressions(alias, assignments, seen)...)
			return
		}
		types = append(types, goTypeExpression{Expr: e, IsType: isType, Result: result})
	}
	switch decl := id.Obj.Decl.(type) {
	case *ast.Field:
		add(decl.Type, true, 0)
	case *ast.FuncDecl, *ast.TypeSpec:
		types = append(types, goTypeExpression{Expr: id, IsType: true})
	case *ast.ValueSpec:
		if decl.Type != nil {
			add(decl.Type, true, 0)
		} else {
			for _, expr := range assignments.values[id.Obj] {
				add(expr.Expr, false, expr.Result)
			}
		}
	case *ast.AssignStmt:
		// go/parser represents := range bindings as a synthetic assignment whose
		// sole RHS is UnaryExpr{Op: RANGE}; do not treat its index as the element.
		if len(decl.Rhs) == 1 {
			if expr, ok := decl.Rhs[0].(*ast.UnaryExpr); ok && expr.Op == token.RANGE {
				for i, lhs := range decl.Lhs {
					if name, ok := lhs.(*ast.Ident); ok && name.Obj == id.Obj {
						projection := "range_key"
						if i == 1 {
							projection = "range_value"
						}
						types = append(types, goTypeExpression{Expr: expr.X, Projection: projection})
					}
				}
			}
		}
		for _, expr := range assignments.values[id.Obj] {
			add(expr.Expr, false, expr.Result)
		}
	}
	return types
}

func goCallableTargets(expr ast.Expr, assignments goBindings, describe func(ast.Expr) *GoType, hints *usageHints) []CallTarget {
	var targets []CallTarget
	seen := map[*ast.Object]bool{}
	var visit func(ast.Expr)
	visit = func(expr ast.Expr) {
		callee, _ := goTypeApplication(ast.Unparen(expr))
		switch e := callee.(type) {
		case *ast.Ident:
			if e.Obj == nil || e.Obj.Kind == ast.Fun {
				targets = append(targets, CallTarget{NameSpan: assignments.at(e), Name: e.Name, Kind: "function", Basis: "callable_binding"})
				return
			}
			if seen[e.Obj] {
				return
			}
			seen[e.Obj] = true
			for _, v := range assignments.values[e.Obj] {
				if v.Result == 0 {
					visit(v.Expr)
				}
			}
		case *ast.SelectorExpr:
			if id, ok := e.X.(*ast.Ident); ok && id.Obj == nil {
				targets = append(targets, CallTarget{NameSpan: assignments.at(e.Sel), Name: e.Sel.Name, Module: id.Name, Kind: "function", Basis: "callable_binding"})
				return
			}
			receivers := goMemberReceiverTypes(e.X, assignments, describe)
			var typed []*GoType
			for _, recv := range receivers {
				if recv.Name == "" && !recv.projected() {
					continue
				}
				typed = append(typed, recv)
				if !recv.projected() {
					targets = append(targets, CallTarget{Name: e.Sel.Name, Kind: "method", ReceiverType: recv.Name, Module: recv.Module, Basis: "receiver_type"})
				}
			}
			_, variable := e.X.(*ast.Ident)
			if len(typed) > 0 {
				hints.Methods = append(hints.Methods, methodSelector{at: assignments.at(e.Sel), name: e.Sel.Name, receivers: typed, allowName: variable})
			} else if variable {
				targets = append(targets, CallTarget{Name: e.Sel.Name, Kind: "method", Basis: "method_name"})
			}
		}
	}
	visit(expr)
	return targets
}

// Follow only local initializers. A later write, an escaped address or
// a package variable cannot establish a stable callback source.
func (b goBindings) stableSource(expr ast.Expr) ast.Expr {
	source, _ := goTypeApplication(ast.Unparen(expr))
	id, ok := source.(*ast.Ident)
	if !ok || id.Obj == nil || id.Obj.Kind != ast.Var {
		return source
	}
	if b.unstable[id.Obj] || len(b.selectors[id.Obj]) != 0 {
		return nil
	}
	if _, parameter := id.Obj.Decl.(*ast.Field); parameter {
		return id
	}
	if saved, ok := b.sources[id.Obj]; ok {
		return saved
	}
	values := b.values[id.Obj]
	if len(values) != 1 || values[0].Result != 0 {
		return nil
	}
	b.sources[id.Obj] = nil
	b.sources[id.Obj] = b.stableSource(values[0].Expr)
	return b.sources[id.Obj]
}

func enrichGoCallTargets(f *Facts, nodes map[Span]*ast.CallExpr, assignments goBindings, describe func(ast.Expr) *GoType, arguments []canopy.CallArgumentFact, expressions map[Span]ast.Expr) map[Span]bool {
	if f.Values == nil {
		f.Values = &ir.ValueFlow{}
	}
	v := f.Values
	v.FixedArity = true
	v.ParameterSites = map[Span][]Span{}
	v.Arguments = map[Span][]Span{}
	v.Values = map[Span]ir.ValueExpr{}
	v.Literals = map[Span]ir.ObjectLiteral{}
	v.ReceiverUses = map[Span][]Span{}
	callbacks := map[Span]bool{}
	entry := func(obj *ast.Object) Span {
		start := assignments.fset.Position(obj.Pos()).Offset
		return Span{Start: start, End: start + len(obj.Name)}
	}
	parameter := func(id *ast.Ident) Span {
		site := entry(id.Obj)
		callbacks[site] = true
		return site
	}
	// A struct copy may have other field reads. Defer the implicit
	// address check to member selection, keeping explicit escapes blocked.
	objects := assignments
	objects.selectors = nil
	objects.sources = map[*ast.Object]ast.Expr{}
	var operand func(Span, ast.Expr)
	object := func(at Span, expr ast.Expr) bool {
		source := objects.stableSource(expr)
		var site Span
		switch e := source.(type) {
		case *ast.Ident:
			if e.Obj == nil || e.Obj.Kind != ast.Var {
				return false
			}
			if _, pointer := ast.Unparen(e.Obj.Decl.(*ast.Field).Type).(*ast.StarExpr); pointer {
				return false
			}
			site = parameter(e)
		case *ast.CompositeLit:
			site = assignments.at(e)
			if _, ok := v.Literals[site]; !ok {
				lit, complete := assignments.keyedLiteral(e, describe(e.Type))
				if !complete {
					return false
				}
				v.Literals[site] = lit
				v.Values[site] = ir.ValueExpr{Op: ir.ObjectValue}
				for _, elem := range e.Elts {
					value := elem.(*ast.KeyValueExpr).Value
					operand(assignments.at(value), value)
				}
			}
		default:
			return false
		}
		if at != site {
			v.Values[at] = ir.ValueExpr{Op: ir.AliasValue, Input: site}
		}
		return true
	}
	// Keep the actual operand as evidence even when a copy leads to a
	// different source location. Only dispatch may turn it into a call.
	operand = func(at Span, expr ast.Expr) {
		source := assignments.stableSource(expr)
		if source == nil {
			object(at, expr)
			return
		}
		site := assignments.at(source)
		switch e := source.(type) {
		case *ast.CompositeLit:
			object(at, expr)
			return
		case *ast.FuncLit:
			v.Values[site] = ir.ValueExpr{Op: ir.FunctionType, Input: site}
		case *ast.Ident:
			if e.Obj == nil || e.Obj.Kind == ast.Fun {
				v.Values[site] = ir.ValueExpr{Op: ir.ValueName, Name: e.Name}
				v.CallbackNames = append(v.CallbackNames, site)
			} else if e.Obj.Kind == ast.Var {
				site = parameter(e)
			} else {
				return
			}
		case *ast.SelectorExpr:
			pkg, ok := e.X.(*ast.Ident)
			if !ok || pkg.Obj != nil {
				receiver := assignments.at(e.X)
				if object(receiver, e.X) {
					v.Values[at] = ir.ValueExpr{Op: ir.MemberValue, Input: receiver, Selector: assignments.at(e.Sel), Name: e.Sel.Name}
				}
				return
			}
			v.Values[site] = ir.ValueExpr{Op: ir.ValueName, Name: e.Sel.Name, Qualifier: pkg.Name}
			v.CallbackNames = append(v.CallbackNames, site)
		default:
			return
		}
		if at != site {
			v.Values[at] = ir.ValueExpr{Op: ir.AliasValue, Input: site}
		}
	}
	byCall := syntax.ArgumentsByCall(arguments)
	for i := range f.Calls {
		call := &f.Calls[i]
		if call.Builtin {
			continue
		}
		node := nodes[call.Span]
		if node == nil {
			continue
		}
		args := byCall[call.Span]
		hints := usageHints{Arguments: make([]*GoType, len(args))}
		// A possible named target of a mutable callee is insufficient
		// evidence to inject its arguments into that target's body.
		callee := assignments.stableSource(node.Fun)
		if len(args) > 0 && !node.Ellipsis.IsValid() && callee != nil {
			v.Arguments[call.Span] = make([]Span, len(args))
		}
		for _, fact := range args {
			if fact.Spread {
				continue
			}
			at := Span{Start: int(fact.StartByte), End: int(fact.EndByte)}
			arg := expressions[at]
			i := fact.Index
			if slots := v.Arguments[call.Span]; slots != nil {
				slots[i] = at
				operand(at, arg)
			}
			// Start with explicit construction sites, without guessing variable
			// flow, generic substitution or the dynamic value of an interface.
			if address, ok := arg.(*ast.UnaryExpr); ok && address.Op == token.AND {
				arg = address.X
			}
			if literal, ok := arg.(*ast.CompositeLit); ok {
				switch literal.Type.(type) {
				case *ast.Ident, *ast.SelectorExpr:
					hints.Arguments[i] = describe(literal.Type)
				}
			}
		}
		if call.Blocked {
			switch e := callee.(type) {
			case *ast.SelectorExpr:
				at := assignments.at(e.X)
				if object(at, e.X) {
					v.Values[call.Span] = ir.ValueExpr{Op: ir.MethodResult, Input: at, Selector: assignments.at(e.Sel), Name: e.Sel.Name}
				}
			case *ast.FuncLit:
				hints.Literal = assignments.at(e)
			case *ast.Ident:
				if e.Obj != nil && e.Obj.Kind == ast.Var {
					v.Values[call.Span] = ir.ValueExpr{Op: ir.CallResult, Input: parameter(e)}
				}
			}
			call.Targets = goCallableTargets(node.Fun, assignments, describe, &hints)
		}
		call.Extension = hints
	}
	// Every alias in a copy chain shares the same initializer or entry.
	for obj, uses := range assignments.selectors {
		var anchor Span
		if _, ok := obj.Decl.(*ast.Field); ok {
			anchor = entry(obj)
		} else {
			switch source := objects.sources[obj].(type) {
			case *ast.CompositeLit:
				anchor = assignments.at(source)
			case *ast.Ident:
				if source.Obj != nil && source.Obj.Kind == ast.Var {
					anchor = entry(source.Obj)
				}
			}
		}
		if anchor.End != 0 && (callbacks[anchor] || v.Values[anchor].Op == ir.ObjectValue) {
			v.ReceiverUses[anchor] = append(v.ReceiverUses[anchor], uses...)
		}
	}
	return callbacks
}

func (b goBindings) at(expr ast.Expr) Span {
	return Span{Start: b.fset.Position(expr.Pos()).Offset, End: b.fset.Position(expr.End()).Offset}
}

func goAssignments(file *ast.File, fset *token.FileSet, imports []Import) goBindings {
	assignments := goBindings{
		fset: fset, imports: imports,
		values:    map[*ast.Object][]goAssignment{},
		guards:    map[*ast.Object]*ast.TypeSwitchStmt{},
		sources:   map[*ast.Object]ast.Expr{},
		selectors: map[*ast.Object][]Span{},
		unstable:  map[*ast.Object]bool{},
	}
	escape := func(expr ast.Expr) {
		if sel, ok := ast.Unparen(expr).(*ast.SelectorExpr); ok {
			expr = sel.X
		}
		if id, ok := ast.Unparen(expr).(*ast.Ident); ok && id.Obj != nil {
			assignments.unstable[id.Obj] = true
		}
	}
	record := func(names []ast.Expr, values []ast.Expr) {
		tuple := false
		if len(values) == 1 && len(names) > 1 {
			_, tuple = values[0].(*ast.CallExpr)
		}
		for i, lhs := range names {
			if _, field := ast.Unparen(lhs).(*ast.SelectorExpr); field {
				escape(lhs)
			}
			id, ok := ast.Unparen(lhs).(*ast.Ident)
			if !ok || id.Obj == nil || assignments.guards[id.Obj] != nil {
				continue
			}
			// Only a local initializer establishes a stable source. A single
			// later write may be conditional, and package storage is shared.
			if id.Obj.Pos() != id.Pos() || file.Scope.Lookup(id.Name) == id.Obj {
				assignments.unstable[id.Obj] = true
			}
			if tuple {
				assignments.values[id.Obj] = append(assignments.values[id.Obj], goAssignment{values[0], i})
			} else if i < len(values) {
				assignments.values[id.Obj] = append(assignments.values[id.Obj], goAssignment{values[i], 0})
			}
		}
	}
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.TypeSwitchStmt:
			if guard, ok := n.Assign.(*ast.AssignStmt); ok && guard.Tok == token.DEFINE && len(guard.Lhs) == 1 {
				if id, ok := guard.Lhs[0].(*ast.Ident); ok && id.Obj != nil {
					assignments.guards[id.Obj] = n
				}
			}
		case *ast.AssignStmt:
			record(n.Lhs, n.Rhs)
		case *ast.RangeStmt:
			if n.Tok == token.ASSIGN {
				record([]ast.Expr{n.Key, n.Value}, nil)
			}
		case *ast.UnaryExpr:
			if n.Op == token.AND {
				escape(n.X)
			}
		case *ast.SelectorExpr:
			// A method call or method value may implicitly take &f for
			// a pointer receiver. Method sets are not available here.
			switch base := ast.Unparen(n.X).(type) {
			case *ast.Ident:
				if base.Obj != nil && base.Obj.Kind == ast.Var {
					assignments.selectors[base.Obj] = append(assignments.selectors[base.Obj], assignments.at(n.Sel))
				}
			case *ast.SelectorExpr:
				// A named function field can itself have pointer methods.
				escape(base)
			}
		case *ast.ValueSpec:
			names := make([]ast.Expr, len(n.Names))
			for i, name := range n.Names {
				names[i] = name
			}
			record(names, n.Values)
		}
		return true
	})
	return assignments
}
