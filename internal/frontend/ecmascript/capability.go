package ecmascript

import "github.com/compforge/codegraph/internal/frontend/adapters"

func Describe(language string) adapters.Capability {
	cap := adapters.Capability{
		Documentation: true,
		SourceItems:   []string{"Import", "Export"},
		Language:      language,
		Organizations: []string{"Module"},
		Declarations:  []string{"Class", "Constructor", "Function", "Method", "Variable", "Constant", "Field", "Property", "Interface", "TypeAlias", "Enum", "Namespace"},
		References:    []string{"calls", "reads", "writes", "uses_type", "captures", "extends", "decorates"},
		Relations:     []string{"in_namespace", "occurs_in", "binds_to", "aliases", "exports", "decorates", "declares", "contains", "encloses", "imports", "uses", "calls", "reads", "writes", "uses_type", "captures", "extends"},
		Markers:       []string{"spec", "case", "rule", "link", "doc"},
	}
	cap.Limitations = []string{
		"Partial Compilation uses only admitted documents. Computed declarations, callbacks and flow-sensitive type inference have partial coverage.",
		"JS, TS and TSX share one checker. A factory result requires a callee binding consistent with the checked signature, including through immutable aliases.",
		"With the default checker, union property origins support reads and writes only. Every alternative must support the operation.",
		"An optional method or callback declaration can establish a callee read. Replacing an optional method requires a writable signature and a compatible value. Dispatch requires independent evidence.",
		"Optional field writes require one writable declaration. Unresolved value types can preserve the write without proving value flow.",
		"An optional property check can exclude null and undefined from one receiver type. It cannot select a variant by an optional tag.",
		"Object bindings read static property keys from initializers, implemented parameters and for-of elements. Rest names do not identify a source property.",
		"Member dispatch requires a static key and a stable receiver. A replaced method needs independent evidence of the reaching function value.",
		"Callback dispatch requires stable operands at every observed direct call. Factory results used as callables require a complete synchronous return summary.",
	}
	if language == "typescript" || language == "tsx" {
		cap.Relations = append(cap.Relations, "implements", "overrides")
		cap.Limitations = append(cap.Limitations,
			"Type queries can follow type-only re-exports to a value declaration. Runtime calls require a value binding.",
			"Declaration summaries are scoped to TS and TSX documents under Root. External overload resolution requires declaration files.",
			"Local namespace selectors require explicit exports on a single SDK namespace declaration.",
			"Function and class method overloads require consecutive signatures followed by a single implementation in the same scope.",
			"Method contracts require explicit heritage, unique source declarations and a checked, assignable signature.")
	}
	return cap
}
