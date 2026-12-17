package syntax

import "github.com/compforge/codegraph/internal/semantic"

func (x ModuleExtractor) hasVisibleImport(f *Facts, name, receiver string, span Span, space semantic.BindingSpace) bool {
	local := name
	if receiver != "" {
		local = receiver
	}
	// Extraction records possible import syntax. Linking to a specific item
	// requires the later reaching definitions pass.
	if site, ok := x.lexical.InlineImport(span); ok {
		b := f.Imports[site.Import].Bindings[site.Binding]
		return b.Namespace == (receiver != "") && b.Local == local
	}
	for _, b := range x.lexical.LookupIn(local, span, space) {
		if b.Kind == "import" && f.Imports[b.Item.Import].Bindings[b.Item.Binding].Namespace == (receiver != "") {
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
		if r.Receiver != "" {
			visible := x.lexical.LookupIn(r.Receiver, r.Span, r.Space())
			if len(visible) > 0 && !semantic.HasImport(visible) {
				f.RecordLocal(r.Span, -1)
			}
		}
	}
}
