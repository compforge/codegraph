package golang

import (
	"go/ast"
	"go/token"

	canopy "m31labs.dev/canopy/pkg/facts"

	"github.com/compforge/codegraph/internal/frontend/syntax"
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
	imports  []Import
	fset     *token.FileSet
	values   map[*ast.Object][]goAssignment
	guards   map[*ast.Object]*ast.TypeSwitchStmt
	unstable map[*ast.Object]bool // storage can change independently of its initializer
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
	var visit func(ast.Expr, bool)
	visit = func(expr ast.Expr, stable bool) {
		callee, _ := goTypeApplication(ast.Unparen(expr))
		switch e := callee.(type) {
		case *ast.FuncLit:
			if stable {
				hints.Literal = assignments.at(e)
			}
		case *ast.Ident:
			if e.Obj == nil || e.Obj.Kind == ast.Fun {
				targets = append(targets, CallTarget{NameSpan: assignments.at(e), Name: e.Name, Kind: "function", Basis: "callable_binding"})
				return
			}
			if seen[e.Obj] {
				return
			}
			seen[e.Obj] = true
			values := assignments.values[e.Obj]
			stable = stable && len(values) == 1 && !assignments.unstable[e.Obj]
			for _, v := range values {
				if v.Result == 0 {
					visit(v.Expr, stable)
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
	visit(expr, true)
	return targets
}

func enrichGoCallTargets(f *Facts, nodes map[Span]*ast.CallExpr, assignments goBindings, describe func(ast.Expr) *GoType, arguments []canopy.CallArgumentFact, expressions map[Span]ast.Expr) {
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
		for _, fact := range args {
			if fact.Spread {
				continue
			}
			arg := expressions[Span{Start: int(fact.StartByte), End: int(fact.EndByte)}]
			i := fact.Index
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
			call.Targets = goCallableTargets(node.Fun, assignments, describe, &hints)
		}
		call.Extension = hints
	}
}

func (b goBindings) at(expr ast.Expr) Span {
	return Span{Start: b.fset.Position(expr.Pos()).Offset, End: b.fset.Position(expr.End()).Offset}
}

func goAssignments(file *ast.File, fset *token.FileSet, imports []Import) goBindings {
	assignments := goBindings{
		fset: fset, imports: imports,
		values:   map[*ast.Object][]goAssignment{},
		guards:   map[*ast.Object]*ast.TypeSwitchStmt{},
		unstable: map[*ast.Object]bool{},
	}
	record := func(names []ast.Expr, values []ast.Expr) {
		tuple := false
		if len(values) == 1 && len(names) > 1 {
			_, tuple = values[0].(*ast.CallExpr)
		}
		for i, lhs := range names {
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
	addressTaken := func(expr ast.Expr) {
		if id, ok := ast.Unparen(expr).(*ast.Ident); ok && id.Obj != nil {
			assignments.unstable[id.Obj] = true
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
				addressTaken(n.X)
			}
		case *ast.SelectorExpr:
			// A method call or method value may implicitly take &f for
			// a pointer receiver. Method sets are not available here.
			addressTaken(n.X)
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
