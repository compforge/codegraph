package ecmascript

import (
	"strings"

	"github.com/compforge/codegraph/internal/language/syntax"
	"github.com/compforge/codegraph/internal/semantic"
	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

func addModuleImport(f *Facts, n *gts.Node, lang *gts.Language) *semantic.Import {
	raw := n.Text(f.Source)
	imp := semantic.Import{Path: raw, Span: syntax.NodeSpan(n)}
	if n.Type(lang) == "string" && len(raw) >= 2 && !strings.Contains(raw, "\\") {
		imp.Path = raw[1 : len(raw)-1]
	} else {
		imp.Dynamic = true
		f.Issues = append(f.Issues, semantic.Issue{Code: "dynamic_import", Message: "import target is not a plain string literal", Subject: "relations", Relation: "imports", Span: imp.Span})
	}
	f.Imports = append(f.Imports, imp)
	return &f.Imports[len(f.Imports)-1]
}

// +spec=An inline type import selects an export at this use only. It introduces no name in the enclosing scope.
// +link=component://docs/languages.md
func addTypeImport(f *Facts, n *gts.Node, lang *gts.Language) {
	source := n.ChildByFieldName("argument", lang)
	if source == nil {
		return
	}
	imp := addModuleImport(f, source, lang)
	qualifier := n.ChildByFieldName("qualifier", lang)
	b := semantic.ImportBinding{TypeOnly: true, Span: syntax.NodeSpan(n)}
	if qualifier != nil && qualifier.Type(lang) == "type_identifier" {
		b.Name, b.NameSpan = qualifier.Text(f.Source), syntax.NodeSpan(qualifier)
		imp.Names = []string{b.Name}
	} else {
		b.Namespace = true
		if qualifier != nil {
			// A qualified path belongs to the imported namespace. None of its
			// segments can refer to a same-named declaration in this file.
			syntax.Walk(qualifier, func(part *gts.Node) {
				f.RecordLocal(syntax.NodeSpan(part), -1)
			})
			f.Issues = append(f.Issues, semantic.Issue{Code: "unsupported_import_qualifier", Subject: "relations", Relation: "uses_type", Span: syntax.NodeSpan(qualifier), Message: qualifier.Text(f.Source)})
		}
	}
	imp.Bindings = []semantic.ImportBinding{b}
}

// Static imports keep the module specifier separately from the source items it binds.
func addStaticImport(f *Facts, n *gts.Node, lang *gts.Language) {
	source := n.ChildByFieldName("source", lang)
	if source == nil && n.Type(lang) == "import_statement" {
		for i := 0; i < n.NamedChildCount(); i++ {
			if clause := n.NamedChild(i); clause.Type(lang) == "import_require_clause" {
				source = clause.ChildByFieldName("source", lang)
				break
			}
		}
	}
	if source == nil {
		return
	}
	imp := addModuleImport(f, source, lang)
	reExport := n.Type(lang) == "export_statement"
	wholeModule := false
	for _, item := range grammars.ImportItems(n, lang) {
		b := semantic.ImportBinding{
			Name:     string(f.Source[item.NameRange.StartByte:item.NameRange.EndByte]),
			Local:    string(f.Source[item.BindingRange.StartByte:item.BindingRange.EndByte]),
			ReExport: reExport, Span: syntax.NodeSpan(n), TypeOnly: item.TypeOnly,
			ItemSpan: syntax.ByteSpan(item.Range), NameSpan: syntax.ByteSpan(item.BindingRange),
		}
		switch item.Kind {
		case "named":
			imp.Names = append(imp.Names, b.Name)
		case "default":
			b.Name = "default"
			wholeModule = true
		case "namespace", "module":
			b.Namespace = true
			if !reExport {
				b.Name = ""
			}
			wholeModule = true
		case "wildcard":
			b.Local = "*"
		}
		imp.Bindings = append(imp.Bindings, b)
	}
	if wholeModule {
		imp.Names = nil
	}
}
