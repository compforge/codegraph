package python

import "github.com/compforge/codegraph/internal/semantic"

// +spec=Directives apply to the entire block. A named expression binds outside all enclosing comprehensions, up to the first function or module.
// +why=An enclosing binding may follow the nested function that names it.
// +link=component://docs/compiler.md
// +case=component://tests/semantics/scope_analysis_test.go
func (Dialect) AnalyzeScopes(facts *semantic.ScopeFacts) *semantic.SymbolTable {
	table := facts.BeginAnalysis()
	// Class bodies supply the evaluation environment for bases, defaults
	// and the first iterable, but do not enclose method or comprehension bodies.
	for i, scope := range table.Scopes {
		if scope.Parent >= 0 && table.Scopes[scope.Parent].Kind == "class" {
			table.Scopes[i].Parent = table.Scopes[scope.Parent].Parent
		}
	}
	// +spec=Within one Python import statement the last store to a name wins.
	// +case=component://tests/semantics/python_import_bindings_test.go
	// +link=component://docs/compiler.md
	type importName struct {
		statement Span
		name      string
	}
	lastImport := map[importName]semantic.ImportSite{}
	directives := scopeDirectives{}
	for _, b := range facts.Sites {
		if b.Kind == "import" {
			lastImport[importName{b.Span, b.Name}] = b.Item
			continue
		}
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
		case "import":
			if lastImport[importName{b.Span, b.Name}] != b.Item {
				continue
			}
		case "named_expression":
			for isComprehension(table.Scopes[b.Scope]) {
				b.Scope = table.Scopes[b.Scope].Parent
			}
			b.Kind = "local"
		}
		if b.Kind == "local" {
			if directives[b.Scope][b.Name] != "" {
				continue
			}
			if previous := table.Declared(b.Scope, b.Name, semantic.BothSpaces); len(previous) == 1 && previous[0].Kind == "local" && previous[0].Target >= 0 {
				continue
			}
		}
		table.Add(b)
	}
	for scope, names := range directives {
		for name, directive := range names {
			dest := 0
			if directive == "nonlocal_statement" {
				dest = directives.nonlocal(table, scope, name)
			}
			table.Redirect(scope, name, dest)
		}
	}
	// +spec=Only unconditional import stores to the same lexical name can supersede one another across statements.
	// +case=component://tests/semantics/python_import_bindings_test.go
	// +link=component://docs/compiler.md
	table.AnalyzeSequentialStores(facts.DirectStores)
	return table
}

func isComprehension(scope semantic.Scope) bool {
	return scope.Kind == "comprehension" || scope.Kind == "generator"
}

type scopeDirectives map[int]map[string]string

func (directives scopeDirectives) nonlocal(table *semantic.SymbolTable, scope int, name string) int {
	for i := table.Scopes[scope].Parent; i > 0; i = table.Scopes[i].Parent {
		if table.Scopes[i].Kind != "function" {
			continue
		}
		if directives[i][name] == "global_statement" {
			break
		}
		if len(table.Declared(i, name, semantic.BothSpaces)) > 0 {
			return i
		}
	}
	return -1
}
