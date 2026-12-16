package syntax

import "github.com/compforge/codegraph/internal/semantic"

func (x ModuleExtractor) hasVisibleImport(f *Facts, name, receiver string, span Span, space semantic.BindingSpace) bool {
	local := name
	if receiver != "" {
		local = receiver
	}
	for _, imp := range f.Imports {
		for _, b := range imp.Bindings {
			if b.ReExport || b.Local != local || b.Namespace != (receiver != "") {
				continue
			}
			visible := x.lexical.LookupIn(local, span, space)
			if len(visible) != 1 || visible[0].Kind != "import" || visible[0].Span != b.Span {
				continue
			}
			return true
		}
	}
	return false
}

func (x ModuleExtractor) bindModuleReferences(f *Facts) {
	for i := range f.References {
		r := &f.References[i]
		if r.Member && r.Receiver == "" {
			f.RecordLocal(r.Span, -1)
			continue
		}
		receiver := r.Receiver
		if receiver == "" {
			for _, imp := range f.Imports {
				for _, binding := range imp.Bindings {
					if binding.Namespace && binding.Local == r.Name {
						receiver = r.Name
					}
				}
			}
		}
		if receiver != "" {
			visible := x.lexical.LookupIn(receiver, r.Span, r.Space())
			if len(visible) > 0 && (len(visible) != 1 || visible[0].Kind != "import") {
				f.RecordLocal(r.Span, -1)
			}
		}
	}
}
