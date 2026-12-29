package ir

import "github.com/compforge/codegraph/pkg/resource"

// CallResolution owns the inputs and working tables needed through the last
// dispatch operation. Completed call sites, bindings and work counters belong
// to Graph and remain available to dependency discovery and diagnostics.
type CallResolution struct {
	Inputs            CallInputs
	Hierarchy         *TypeHierarchy
	Names             map[SourceLocation]NameBinding
	Callables         map[SourceLocation]CallableBinding
	FunctionSummaries map[string]map[Span]FunctionSummary
	InterfaceDispatch InterfaceDispatch
	// ParameterInputs indexes observed calls by the parameter's entry definition.
	ParameterInputs map[SourceLocation][]ArgumentBinding
	Conversions     map[SourceLocation]bool // proven type applications without a bindable callee token
	callees         map[SourceLocation]int

	// Attached only after detaching the file table or decoding a checkpoint.
	documents *documentIndex
}

var _ resource.Resource = (*CallResolution)(nil)

// +spec=Resolution owns the remaining value flows and reaching definitions.
// Remove the references from the compilation's private table. The original
// extraction facts can still belong to a builder or another compilation.
// +link=component://docs/ir/README.md#事实的生命周期
func (r *CallResolution) Release() {
	if x := r.documents; x != nil {
		x.Reaching = nil
		for path, file := range x.Files {
			if file.Values != nil {
				file.Values = nil
				x.Files[path] = file
			}
		}
	}
	*r = CallResolution{}
}
