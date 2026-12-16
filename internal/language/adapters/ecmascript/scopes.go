package ecmascript

import "github.com/compforge/codegraph/internal/semantic"

// AnalyzeScopes hoists var, including loop bindings, to the nearest variable
// environment. Block declarations keep their written scope.
func (*Dialect) AnalyzeScopes(facts *semantic.ScopeFacts) *semantic.SymbolTable {
	table := facts.BeginAnalysis()
	for _, b := range facts.Sites {
		b.Space = semantic.ValueSpace
		switch b.Kind {
		case "interface_declaration", "type_alias_declaration":
			b.Kind, b.Space = "declaration", semantic.TypeSpace
		case "class_declaration", "enum_declaration", "internal_module":
			b.Kind, b.Space = "declaration", semantic.BothSpaces
		case "function_declaration", "generator_function_declaration":
			b.Kind = "declaration"
		case "import":
			// Export linking determines which meanings an alias supplies.
			b.Space = semantic.BothSpaces
		case "var":
			for table.Scopes[b.Scope].Kind == "block" {
				b.Scope = table.Scopes[b.Scope].Parent
			}
			b.Kind = "local"
		}
		table.Add(b)
	}
	return table
}
