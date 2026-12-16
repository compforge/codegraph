package syntax

import "github.com/compforge/codegraph/internal/semantic"

// Every use consults the same lexical index. Unknown local bindings shadow a
// declaration just as known ones do; namespace membership cannot bypass them.
func (x ModuleExtractor) hasBindingConflict(use, target Span, name string, space semantic.BindingSpace) bool {
	bindings := x.lexical.LookupIn(name, use, space)
	for _, b := range bindings {
		if b.Span != target {
			return true
		}
	}
	return false
}
