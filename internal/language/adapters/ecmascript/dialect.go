package ecmascript

import "github.com/compforge/codegraph/internal/ir"

type Dialect struct {
	moduleSyntax
	f      *Facts
	layout *ir.ScopeFacts
}

func recordExport(f *Facts, name, local string, span, nameSpan ir.Span, typeOnly bool) {
	for _, e := range f.ExportItems {
		if e.Name == name && e.Span == span {
			return
		}
	}
	f.ExportItems = append(f.ExportItems, ir.ExportItem{Name: name, Local: local, Span: span, NameSpan: nameSpan, TypeOnly: typeOnly})
}
