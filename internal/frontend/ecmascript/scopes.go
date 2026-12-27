package ecmascript

import (
	"github.com/buke/typescript-go-internal/v7/pkg/ast"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

// +spec=The SDK distinguishes type, value and namespace meanings. A namespace
// containing only types does not shadow an outer runtime value.
// +link=component://docs/frontend/typescript.md#可见性与类型关系
func declarationSpace(n *ast.Node) ir.BindingSpace {
	meaning := ast.GetMeaningFromDeclaration(n)
	var space ir.BindingSpace
	if meaning&ast.SemanticMeaningType != 0 {
		space |= ir.TypeSpace
	}
	if meaning&ast.SemanticMeaningValue != 0 {
		space |= ir.ValueSpace
	}
	if meaning&ast.SemanticMeaningNamespace != 0 {
		space |= ir.NamespaceSpace
	}
	return space
}

// AnalyzeScopes hoists var, including loop bindings, to the nearest variable
// environment. Block declarations keep their written scope.
func (*Dialect) AnalyzeScopes(facts *ir.ScopeFacts) *ir.SymbolTable {
	table := facts.BeginAnalysis()
	for _, b := range facts.Sites {
		switch b.Kind {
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
