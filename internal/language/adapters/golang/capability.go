package golang

import "github.com/compforge/codegraph/internal/language/adapters"

func Describe(language string) adapters.Capability {
	return adapters.Capability{
		Documentation: true,
		Entrypoints:   true,
		SourceItems:   []string{"Import"},
		Language:      "go",
		Organizations: []string{"Module", "Package"},
		Declarations:  []string{"Function", "Method", "Struct", "Interface", "Field", "Type", "TypeAlias", "Variable", "Constant"},
		References:    []string{"calls", "reads", "writes", "uses_type", "captures", "extends"},
		Relations:     []string{"in_namespace", "occurs_in", "binds_to", "aliases", "declares", "contains", "encloses", "imports", "uses", "calls", "reads", "writes", "uses_type", "captures", "extends", "implements"},
		Markers:       []string{"spec", "case", "rule", "link", "doc"},
		Limitations:   []string{"entrypoints are non-generic Go functions with no parameters or results: init, or main in package main; framework callbacks and test harness entrypoints are not inferred", "documentation preserves AST-attached leading comment groups on supported declarations; multi-spec group comments are not assigned to individual declarations", "a callee bound to one named type or type alias contributes uses_type without a call site", "static package functions plus constrained receiver methods, embedded-interface method lookup and syntax-bound callable aliases with cross-file result types; no runtime dispatch proof; concrete literal arguments to named interface parameters of static functions add speculative interface-call candidates, keyed by interface identity rather than object flow", "function literals own their body calls and bind direct invocations and stable local copies at the func keyword", "observed arguments to fixed-arity functions and bound methods supply speculative callback targets only with complete, stable inputs", "direct function fields of named structs follow stable keyed initializers and by-value arguments, excluding promoted fields and pointer escapes", "references use lexical binding or constrained name matches within Go packages and same-file module declarations", "variables and constants retain each declared name, including shared declarations; selectors can use package variables with explicit types or composite initializers and slice elements after slices.Clone", "go/parser declarations retain named and anonymous nested members with dotted ownership; variadic parameters supply slice elements, explicit receiver arguments specialize struct fields and container elements across packages, projected receivers can establish external origin from their type document, anonymous structs supply field types, and explicit container types supply elided literal keys; selectors follow unique shortest field and method promotion paths with pointer receiver and addressability checks; single non-nil type switch cases narrow guard types", "interface embedding binds extends; same-package direct methods with compatible signatures produce constrained implements for the value or pointer method set; unresolved signatures retain speculative type candidates; implements inference excludes promoted methods; empty and embedded/type-term interfaces are excluded from inference", "module ownership uses supplied go.mod declarations or ModulePath/GoModules context; directories do not nest packages", "go/types selects fields and methods within the admitted snapshot; build tags, host dependencies and whole-project type validation are excluded", "marker syntax: declaration comments using +kind=payload or +kind:payload"},
	}
}
