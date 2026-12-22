package ecmascript

import "github.com/compforge/codegraph/internal/ir"

// AnalyzeScopes hoists var, including loop bindings, to the nearest variable
// environment. Block declarations keep their written scope.
func (*Dialect) AnalyzeScopes(facts *ir.ScopeFacts) *ir.SymbolTable {
	table := facts.BeginAnalysis()
	for _, b := range facts.Sites {
		b.Space = ir.ValueSpace
		switch b.Kind {
		case "type_parameter":
			b.Space = ir.TypeSpace
		case "interface_declaration", "type_alias_declaration":
			b.Kind, b.Space = "declaration", ir.TypeSpace
		case "enum_declaration", "internal_module":
			b.Kind, b.Space = "declaration", ir.AllSpaces
		case "class_declaration":
			b.Kind, b.Space = "declaration", ir.BothSpaces
		case "function_declaration", "generator_function_declaration":
			b.Kind = "declaration"
		case "import":
			// Export linking determines which meanings an alias supplies.
			b.Space = ir.AllSpaces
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
