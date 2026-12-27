package ecmascript

import (
	"github.com/buke/typescript-go-internal/v7/pkg/ast"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

type Dialect struct {
	moduleSyntax
	f      *Facts
	layout *ir.ScopeFacts
	bodies map[*ast.Node]Span
}

func recordExport(f *Facts, form, name, local string, span, nameSpan ir.Span, typeOnly bool) {
	for _, e := range f.ExportItems {
		if e.Name == name && e.Span == span {
			return
		}
	}
	f.ExportItems = append(f.ExportItems, ir.ExportItem{Form: form, Name: name, Local: local, Span: span, NameSpan: nameSpan, TypeOnly: typeOnly})
}
