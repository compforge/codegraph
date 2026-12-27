package syntax

import "github.com/compforge/codegraph/internal/compiler/ir"

// CollectLexicalImports installs projected aliases and inline uses before scope analysis.
func CollectLexicalImports(l *ir.ScopeFacts, f *Facts) {
	for i, imp := range f.Imports {
		for j, b := range imp.Bindings {
			if b.ReExport {
				continue
			}
			if b.Local != "" {
				l.Add(ir.Binding{Name: b.Local, NameSite: b.NameSpan, Kind: "import", Item: ir.ImportSite{Import: i, Binding: j}, Scope: l.ScopeAt(b.Span), Target: -1, Span: b.Span})
			} else if b.Name != "" {
				l.AddInlineImport(b.NameSpan, i, j)
			}
		}
	}
}
