package syntax

import "github.com/compforge/codegraph/internal/semantic"

func (x ModuleExtractor) hasVisibleImport(f *Facts, name, receiver string, span Span, space semantic.BindingSpace) bool {
	local := name
	if receiver != "" {
		local = receiver
	}
	site, ok := x.lexical.ImportAt(local, span, space)
	if !ok {
		return false
	}
	b := f.Imports[site.Import].Bindings[site.Binding]
	return b.Namespace == (receiver != "") && b.Local == local
}

func (x ModuleExtractor) bindModuleReferences(f *Facts) {
	for i := range f.References {
		r := &f.References[i]
		if r.Member && r.Receiver == "" {
			f.RecordLocal(r.Span, -1)
			continue
		}
		if r.Receiver != "" {
			visible := x.lexical.LookupIn(r.Receiver, r.Span, r.Space())
			if len(visible) > 0 && (len(visible) != 1 || visible[0].Kind != "import") {
				f.RecordLocal(r.Span, -1)
			}
		}
	}
}
