package ecmascript

import (
	"github.com/odvcencio/gotreesitter/grammars"

	"github.com/compforge/codegraph/internal/frontend/syntax"
	"github.com/compforge/codegraph/internal/language/adapters"
)

func Describe(entry grammars.LangEntry) adapters.Capability {
	entry.TagsQuery = grammars.ResolveTagsQuery(entry)
	cap := adapters.Capability{Documentation: true, SourceItems: []string{"Import", "Export"}, Language: entry.Name, Organizations: []string{"Module"}, Declarations: syntax.DeclarationKinds(entry), References: []string{"calls", "reads", "writes", "uses_type", "captures", "extends", "decorates"}, Relations: []string{"in_namespace", "occurs_in", "binds_to", "aliases", "exports", "decorates", "declares", "contains", "encloses", "imports", "uses", "calls", "reads", "writes", "uses_type", "captures", "extends"}, Markers: []string{"spec", "case", "rule", "link", "doc"}, Limitations: []string{"documentation preserves immediately leading standalone JSDoc comments on supported declarations, including export wrappers and single variable declarations; detached and trailing comments are excluded", "declarations include class fields and identifier-keyed object properties with direct function initializers, and deferred function literals; unsupported destructuring and computed members are reported when encountered"}}
	cap.Limitations = append(cap.Limitations, "invocations retain lexical import/global identity and shallow argument facts; resource semantics are explicitly supplied by callers, not inferred from API names", "named base types bind extends; TS/TSX explicit interfaces bind implements; inherited methods follow bound extends edges as constrained targets; runtime MRO and dynamic base expressions are not evaluated", "calls resolve to unshadowed local/imported functions; class constructors and receiver methods have syntax-based candidates; arbitrary runtime dispatch remains unresolved", "imports follow supplied sources, static package entries and explicit tsconfig rootDir/outDir; conditional exports, runtime paths and third-party modules are not evaluated")
	cap.Limitations = append(cap.Limitations, "const destructuring reads exports from awaited literal imports, including known positions in an unshadowed Promise.all array; computed module paths and runtime dispatch are not evaluated")
	if entry.Name == "typescript" || entry.Name == "tsx" {
		cap.Relations = append(cap.Relations, "implements", "overrides")
		cap.Limitations = append(cap.Limitations, "module exports distinguish type and value uses through named and wildcard re-exports; namespace exports retain their own identity")
		cap.Limitations = append(cap.Limitations, "member reads and writes follow explicit types including returned arrow parameters, inferred defaults of unannotated identifier parameters, const aliases, new expressions with one known class, readonly instance field initializers using new, array literals, numeric indices and array callbacks, awaited results and member chains")
		cap.Limitations = append(cap.Limitations, "imported const bindings share declaration types across aliases, re-exports and namespace access. Annotations take precedence over initializers. Mutable exports and ambiguous bindings do not propagate value types")
		cap.Limitations = append(cap.Limitations, "function copies use reaching writes across acyclic branches and early exits; loops, exception handlers and deferred bodies do not inherit flow evidence")
		cap.Limitations = append(cap.Limitations, "class values resolve static members separately from instances and propagate explicit method return types through aliases and await")
		cap.Limitations = append(cap.Limitations, "unannotated TS and TSX callable results follow reachable return operands when every non-nullish alternative resolves. Array map and flatMap use inline or uniquely bound callback results. Only flatMap flattens one array layer. Async results preserve a promise layer. Generators and opaque control transfers are excluded")
		cap.Limitations = append(cap.Limitations, "class and interface members can propagate explicit type arguments from the receiver or a direct extends clause through properties, getters and method results")
		cap.Limitations = append(cap.Limitations, "enum values resolve named constant reads through value bindings. Numeric reverse mappings and computed keys are excluded")
		cap.Limitations = append(cap.Limitations, "contextual typing follows annotations and unique positional arguments of repository functions and methods into inline callbacks, object methods and function properties. Function aliases retain their declaration scope. A typeof query can supply a uniquely bound function signature, including through a type-only import. Functions destructured from awaited literal imports can supply call targets and contextual signatures. Overload selection and spread argument expansion are excluded")
		cap.Limitations = append(cap.Limitations, "explicit type arguments propagate through aliases, function and method results, and contextual callback parameters. Omitted arguments can be inferred from consistent positional values, including array literals. Type parameter bounds provide member and array element types. Default type arguments and constraint compatibility checks are excluded. Unshadowed Pick and Omit support only complete unions of plain string keys or a single plain string key")
		cap.Limitations = append(cap.Limitations, "class receivers support typed fields, constructor parameter properties and InstanceType of a single class value; async object returns supply callback contracts through one Promise layer; nullable conditionals and nullable unions exclude null and undefined from member lookup; instanceof narrows a local or parameter on proven acyclic paths with a uniquely resolved runtime class")
		cap.Limitations = append(cap.Limitations, "union member access requires the operation on every resolved branch, intersections collect contributing declarations. Unknown constituents stop lookup. Strict comparisons on required literal tags and truth tests on boolean literal tags narrow static member paths. String-literal in tests use complete interface and object type shapes. Optional keys remain possible on both paths")
		cap.Limitations = append(cap.Limitations, "override and implementation links match unique methods by signature shape; visibility, static members and generic substitution are not checked")
		cap.References = append(cap.References, "implements")
		cap.Limitations = append(cap.Limitations, "inline type imports resolve a single exported name; nested namespace qualifiers retain only the module dependency")
		cap.Limitations = append(cap.Limitations, "declarations include interface properties/methods and local named namespaces with lexical scope and explicit exports; unsupported signature forms are reported when encountered; namespace merging, dotted declarations and ambient modules are not resolved")
	}
	return cap
}
