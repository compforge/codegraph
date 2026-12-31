package python

import "github.com/compforge/codegraph/internal/frontend/adapters"

func Describe(language string) adapters.Capability {
	cap := adapters.Capability{
		Documentation: true,
		SourceItems:   []string{"Import"},
		Language:      language,
		Declarations:  []string{"Class", "Function", "Method", "Variable", "Field"},
		References:    []string{"calls", "reads", "writes", "uses_type", "captures", "extends", "decorates"},
		Relations:     []string{"in_namespace", "occurs_in", "binds_to", "aliases", "decorates", "declares", "contains", "encloses", "imports", "uses", "calls", "reads", "writes", "uses_type", "captures", "extends"},
		Markers:       []string{"spec", "case", "rule", "link", "doc"},
	}
	cap.Limitations = []string{
		"Partial Compilation uses only admitted documents.",
		"Absolute imports use static search roots and standalone siblings. Runtime changes to sys.path are unknown.",
		"Assigned calls can use a simple class return annotation on an undecorated synchronous module function that does not yield.",
		"An unchanged T | None parameter can narrow to T on the non-None branch of an identity comparison.",
		"Pattern captures require unambiguous bindings. Dynamic matching and exhaustive case coverage are not inferred.",
		"Comprehensions preserve lexical scope without predicting iteration counts or generator execution.",
		"Context manager exception suppression and except* subgroup types remain unknown.",
	}
	cap.Organizations = []string{"Package", "Module"}
	return cap
}
