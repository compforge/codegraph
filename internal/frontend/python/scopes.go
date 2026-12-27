package python

import "github.com/compforge/codegraph/internal/compiler/ir"

// +spec=Directives apply to the entire block. A named expression binds outside all enclosing comprehensions, up to the first function or module.
// +why=An enclosing binding may follow the nested function that names it.
// +link=component://docs/compiler/README.md
// +case=component://tests/semantics/scope_analysis_test.go
func (d *Dialect) AnalyzeScopes(facts *ir.ScopeFacts) *ir.SymbolTable {
	table := facts.BeginAnalysis()
	// Class bodies supply the evaluation environment for bases, defaults
	// and the first iterable, but do not enclose method or comprehension bodies.
	for i, scope := range table.Scopes {
		if scope.Parent >= 0 && table.Scopes[scope.Parent].Kind == "class" {
			table.Scopes[i].Parent = table.Scopes[scope.Parent].Parent
		}
	}
	directives := scopeDirectives{}
	for _, b := range facts.Sites {
		if b.Kind != "global_statement" && b.Kind != "nonlocal_statement" {
			continue
		}
		table.MarkSyntax(b.NameSite)
		if b.Scope == 0 {
			continue
		}
		if directives[b.Scope] == nil {
			directives[b.Scope] = map[string]string{}
		}
		directives[b.Scope][b.Name] = b.Kind
	}
	for _, b := range facts.Sites {
		switch b.Kind {
		case "global_statement", "nonlocal_statement":
			continue
		case "named_expression":
			b.Scope = namedScope(table.Scopes, b.Scope)
			b.Kind = "local"
		}
		if b.Kind == "local" {
			if directives[b.Scope][b.Name] != "" {
				continue
			}
			if previous := table.Declared(b.Scope, b.Name, ir.BothSpaces); len(previous) == 1 && (previous[0].Kind == "parameter" || previous[0].Kind == "local" && previous[0].Target >= 0) {
				continue
			}
		}
		table.Add(b)
	}
	d.scopes.apply(table)
	for scope, names := range directives {
		for name, directive := range names {
			if d.scopes[scope] != nil {
				continue
			}
			dest := 0
			if directive == "nonlocal_statement" {
				dest = directives.nonlocal(table, scope, name)
			}
			table.Redirect(scope, name, dest)
		}
	}
	return table
}

// A named expression writes to the nearest enclosing non-comprehension
// block, even in a generator whose body has not run yet.
func namedScope(scopes []ir.Scope, scope int) int {
	for scopes[scope].Kind == "comprehension" || scopes[scope].Kind == "generator" {
		scope = scopes[scope].Parent
	}
	return scope
}

type scopeDirectives map[int]map[string]string

func (directives scopeDirectives) nonlocal(table *ir.SymbolTable, scope int, name string) int {
	for i := table.Scopes[scope].Parent; i > 0; i = table.Scopes[i].Parent {
		if table.Scopes[i].Kind != "function" {
			continue
		}
		if directives[i][name] == "global_statement" {
			break
		}
		if len(table.Declared(i, name, ir.BothSpaces)) > 0 {
			return i
		}
	}
	return -1
}
