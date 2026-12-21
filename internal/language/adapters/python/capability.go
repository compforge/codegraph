package python

import (
	"sort"

	"github.com/odvcencio/gotreesitter/grammars"

	"github.com/compforge/codegraph/internal/frontend/syntax"
	"github.com/compforge/codegraph/internal/language/adapters"
)

func Describe(entry grammars.LangEntry) adapters.Capability {
	entry.TagsQuery = grammars.ResolveTagsQuery(entry)
	cap := adapters.Capability{Documentation: true, SourceItems: []string{"Import"}, Language: entry.Name, Declarations: syntax.DeclarationKinds(entry), References: []string{"calls", "reads", "writes", "uses_type", "captures", "extends", "decorates"}, Relations: []string{"in_namespace", "occurs_in", "binds_to", "aliases", "decorates", "declares", "contains", "encloses", "imports", "uses", "calls", "reads", "writes", "uses_type", "captures", "extends"}, Markers: []string{"spec", "case", "rule", "link", "doc"}, Limitations: []string{"documentation preserves the first plain string expression in a class/function body, including nested and decorated declarations; bytes, f-strings and later strings are excluded", "grammar-owned declarations include module/class bindings; local and conditional assignments remain lexical bindings except local storage captured by a named nested function"}}
	cap.Limitations = append(cap.Limitations, "named base types bind extends; TS/TSX explicit interfaces bind implements; inherited methods follow bound extends edges as constrained targets; runtime MRO and dynamic base expressions are not evaluated", "calls resolve to unshadowed local/imported functions; named parameter annotations resolve receiver methods through classes visible at the signature; class constructors and untyped receivers have syntax-based candidates; arbitrary runtime dispatch remains unresolved", "imports use local source paths and explicit export bindings; dependency configuration, runtime paths and third-party modules are not evaluated; Python absolute imports are constrained, including unique sibling files for standalone scripts when known roots do not resolve the module")
	cap.Limitations = append(cap.Limitations, "reaching definitions select imports per use and at module exit across branches, loops and try/except/else/finally. Typed handlers may miss. Subgroup handlers can run in sequence. Deferred execution does not establish a unique overwrite")
	cap.Limitations = append(cap.Limitations, "Builtin isinstance and ordinary exception handlers narrow simple receivers with a single resolved class. An except* alias refers to a group. Only common evidence survives loop and handler joins. Custom predicates are excluded")
	cap.Limitations = append(cap.Limitations, "Python compiler scope facts cover function-local shadowing and closure cells. Unavailable compiler scopes use syntax-based lexical analysis.")
	cap.Organizations = []string{"Package", "Module"}
	for _, k := range cap.Declarations {
		if k == "Function" {
			cap.Declarations = append(cap.Declarations, "Method")
			sort.Strings(cap.Declarations)
			break
		}
	}
	return cap
}
