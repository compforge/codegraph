package golang

import (
	"go/ast"
	"go/token"

	"github.com/compforge/codegraph/internal/language/syntax"
	canopy "m31labs.dev/canopy/pkg/facts"
)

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
	values map[*ast.Object][]goAssignment
	guards map[*ast.Object]*ast.TypeSwitchStmt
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

func goObjectTypes(id *ast.Ident, assignments goBindings, seen map[*ast.Object]bool) []CallTarget {
	var hints []CallTarget
	for _, expr := range goObjectTypeExpressions(id, assignments, seen) {
		if expr.Projection != "" || expr.Result != 0 {
			continue
		}
		name, module := goTypeHint(expr.Expr)
		if name != "" {
			hints = append(hints, CallTarget{ReceiverType: name, Module: module})
		}
	}
	return hints
}

func goCallableTargets(expr ast.Expr, basis string, seen map[*ast.Object]bool, assignments goBindings) []CallTarget {
	switch e := expr.(type) {
	case *ast.ParenExpr:
		return goCallableTargets(e.X, basis, seen, assignments)
	case *ast.IndexExpr:
		return goCallableTargets(e.X, basis, seen, assignments)
	case *ast.IndexListExpr:
		return goCallableTargets(e.X, basis, seen, assignments)
	case *ast.Ident:
		if e.Obj == nil {
			return []CallTarget{{Name: e.Name, Kind: "function", Basis: basis}}
		}
		if seen[e.Obj] {
			return nil
		}
		seen[e.Obj] = true
		defer delete(seen, e.Obj)
		if _, ok := e.Obj.Decl.(*ast.FuncDecl); ok {
			return []CallTarget{{Name: e.Name, Kind: "function", Basis: basis}}
		}
		values := assignments.values[e.Obj]
		var out []CallTarget
		for _, value := range values {
			if value.Result == 0 {
				out = append(out, goCallableTargets(value.Expr, "callable_binding", seen, assignments)...)
			}
		}
		return out
	case *ast.SelectorExpr:
		if id, ok := e.X.(*ast.Ident); ok {
			if id.Obj == nil {
				return []CallTarget{{Name: e.Sel.Name, Module: id.Name, Kind: "function", Basis: basis}}
			}
			types := goObjectTypes(id, assignments, map[*ast.Object]bool{})
			if len(types) == 0 {
				return []CallTarget{{Name: e.Sel.Name, Kind: "method", Basis: "method_name"}}
			}
			for i := range types {
				types[i].Name = e.Sel.Name
				types[i].Kind = "method"
				types[i].Basis = "receiver_type"
			}
			return types
		}
		typ, module := goTypeHint(e.X)
		if typ != "" {
			return []CallTarget{{Name: e.Sel.Name, ReceiverType: typ, Module: module, Kind: "method", Basis: "receiver_initialization"}}
		}
	}
	return nil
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
		call.Extension = hints
		// Keep the existing static-function path. Only supplement dispatch it could
		// not represent, preserving lexical binding instead of bare-name guessing.
		if !call.Blocked {
			continue
		}
		call.Targets = goCallableTargets(node.Fun, "callable_binding", map[*ast.Object]bool{}, assignments)
		if selector, ok := goUnwrapInstantiation(node.Fun).(*ast.SelectorExpr); ok {
			hints.Receivers = goMemberReceiverTypes(selector.X, assignments, describe)
			call.Extension = hints
		}
	}
}

func goAssignments(file *ast.File) goBindings {
	assignments := goBindings{values: map[*ast.Object][]goAssignment{}, guards: map[*ast.Object]*ast.TypeSwitchStmt{}}
	record := func(names []ast.Expr, values []ast.Expr) {
		tuple := false
		if len(values) == 1 && len(names) > 1 {
			_, tuple = values[0].(*ast.CallExpr)
		}
		for i, lhs := range names {
			id, ok := lhs.(*ast.Ident)
			if !ok || id.Obj == nil || assignments.guards[id.Obj] != nil {
				continue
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

func goUnwrapInstantiation(expr ast.Expr) ast.Expr {
	for {
		switch e := expr.(type) {
		case *ast.ParenExpr:
			expr = e.X
		case *ast.IndexExpr:
			expr = e.X
		case *ast.IndexListExpr:
			expr = e.X
		default:
			return expr
		}
	}
}
