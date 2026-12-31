package ir

import "github.com/compforge/codegraph/pkg/resource"

// CallResolution owns the inputs and working tables needed through the last
// dispatch operation. Completed call sites, bindings and work counters belong
// to Graph and remain available to dependency discovery and diagnostics.
type CallResolution struct {
	Inputs    CallInputs
	Hierarchy *TypeHierarchy
	Names     map[SourceLocation]NameBinding
	Callables map[SourceLocation]CallableBinding
	Arguments ArgumentIndex

	// Attached only after detaching the file table or decoding a checkpoint.
	documents map[string]Facts
}

var _ resource.Resource = (*CallResolution)(nil)

// Only the private file table can release its remaining flow inputs.
// +link=component://docs/ir/README.md#事实的生命周期
func (r *CallResolution) Release() {
	for path, file := range r.documents {
		if file.Values != nil {
			file.Values = nil
			r.documents[path] = file
		}
	}
	*r = CallResolution{}
}
