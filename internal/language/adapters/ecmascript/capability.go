package ecmascript

import "github.com/compforge/codegraph/internal/language/adapters"

func Describe(language string) adapters.Capability {
	cap := adapters.Capability{
		Documentation: true,
		SourceItems:   []string{"Import", "Export"},
		Language:      language,
		Organizations: []string{"Module"},
		Declarations:  []string{"Class", "Function", "Method", "Variable", "Constant", "Field", "Property", "Interface", "TypeAlias", "Enum", "Namespace"},
		References:    []string{"calls", "reads", "writes", "uses_type", "captures", "extends", "decorates"},
		Relations:     []string{"in_namespace", "occurs_in", "binds_to", "aliases", "exports", "decorates", "declares", "contains", "encloses", "imports", "uses", "calls", "reads", "writes", "uses_type", "captures", "extends"},
		Markers:       []string{"spec", "case", "rule", "link", "doc"},
	}
	cap.Limitations = []string{"Partial Compilation uses only admitted documents. Computed declarations, callbacks and flow-sensitive type inference have partial coverage."}
	if language == "typescript" || language == "tsx" {
		cap.Relations = append(cap.Relations, "implements", "overrides")
		cap.Limitations = append(cap.Limitations,
			"Method contracts require explicit heritage, unique source declarations and a checked, assignable signature.",
			"Object destructuring and member dispatch require static keys. Ordered stores require a stable receiver in the same body.",
			"Callback dispatch requires stable operands at every observed direct call. Factory results require a complete synchronous return summary.",
		)
	}
	return cap
}
