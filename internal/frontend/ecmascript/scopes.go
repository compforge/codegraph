package ecmascript

import (
	"github.com/buke/typescript-go-internal/v7/pkg/ast"

	"github.com/compforge/codegraph/internal/ir"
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
func (d *Dialect) AnalyzeScopes(facts *ir.ScopeFacts) *ir.SymbolTable {
	table := facts.BeginAnalysis()
	// +spec=Overload signatures own their parameter scopes, but only
	// the implementation introduces the function value in the outer scope.
	// +link=component://docs/frontend/typescript.md#函数与方法重载
	signatures := map[int]bool{}
	for _, group := range d.f.DeclarationGroups {
		if d.f.Declarations[group[0]].Kind == "function" {
			for _, ordinal := range group[1:] {
				signatures[ordinal] = true
			}
		}
	}
	for _, b := range facts.Sites {
		if signatures[b.Target] {
			continue
		}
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
