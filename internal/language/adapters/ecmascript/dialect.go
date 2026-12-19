package ecmascript

import (
	"strings"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	canopy "m31labs.dev/canopy/pkg/facts"

	"github.com/compforge/codegraph/internal/frontend/syntax"
	"github.com/compforge/codegraph/internal/ir"
)

// Each extraction keeps these indexes only until lexical binding.
type Dialect struct {
	dynamicImports map[Span]int
	constants      []*gts.Node
	patterns       map[Span][]Span
	unowned        []Span
}

func (d *Dialect) Enrich(f *Facts, tree *gts.Tree, facts canopy.FactSet) {
	// +spec=Destructuring introduces lexical bindings. The enclosing declaration owns dependencies of the shared initializer.
	// +link=component://docs/languages.md
	for _, decl := range facts.Declarations {
		if decl.Kind != syntax.BindingPattern {
			continue
		}
		if d.patterns == nil {
			d.patterns = make(map[Span][]Span)
		}
		owner := Span{Start: int(decl.StartByte), End: int(decl.EndByte)}
		d.patterns[owner] = append(d.patterns[owner], Span{Start: int(decl.NameStartByte), End: int(decl.NameEndByte)})
	}
	d.functionLiterals(f, tree, facts.CallArguments)
	d.recordDeclarationCoverage(f, tree)
	if f.Language != "javascript" {
		parameterProperties(f, tree, facts.Signatures)
	}
	attachDocumentation(f, tree)
	lang := tree.Language()
	arguments := syntax.ArgumentsByCall(facts.CallArguments)
	syntax.Walk(tree.RootNode(), func(n *gts.Node) {
		if n.Type(lang) != "export_statement" || n.ChildByFieldName("source", lang) != nil {
			return
		}
		before := len(f.ExportItems)
		owner := ir.EnclosingDeclaration(*f, syntax.NodeSpan(n))
		for _, field := range []string{"declaration", "value"} {
			if d := n.ChildByFieldName(field, lang); d != nil {
				for _, decl := range f.Declarations {
					if field == "value" && decl.Span != syntax.NodeSpan(d) {
						continue
					}
					if decl.Kind != "property" && decl.Parent == owner && int(d.StartByte()) <= decl.Start && int(d.EndByte()) >= decl.End {
						name := decl.Name
						if strings.HasPrefix(strings.TrimSpace(n.Text(f.Source)), "export default") {
							name = "default"
						}
						recordExport(f, name, decl.Name, syntax.NodeSpan(n), decl.NameSpan, false)
					}
				}
				if d.Type(lang) == "identifier" && strings.HasPrefix(strings.TrimSpace(n.Text(f.Source)), "export default") {
					recordExport(f, "default", d.Text(f.Source), syntax.NodeSpan(n), syntax.NodeSpan(d), false)
				}
			}
		}
		if len(f.ExportItems) == before && strings.HasPrefix(strings.TrimSpace(n.Text(f.Source)), "export default") {
			recordExport(f, "default", "", syntax.NodeSpan(n), ir.Span{}, false)
			f.Issues = append(f.Issues, ir.Issue{Code: "unresolved_export", Message: "default expression has no retained declaration", Subject: "relations", Relation: "exports", Span: syntax.NodeSpan(n)})
		}
		for _, item := range grammars.LocalExportItems(n, lang) {
			local := string(f.Source[item.LocalRange.StartByte:item.LocalRange.EndByte])
			exported := string(f.Source[item.ExportedRange.StartByte:item.ExportedRange.EndByte])
			recordExport(f, exported, local, syntax.ByteSpan(item.Range), syntax.ByteSpan(item.ExportedRange), item.TypeOnly)
		}
	})

	syntax.Walk(tree.RootNode(), func(n *gts.Node) {
		typ := n.Type(lang)
		if typ == "import_statement" || typ == "export_statement" {
			addStaticImport(f, n, lang)
		}
		if typ == "import_type" {
			addTypeImport(f, n, lang)
		}
		if typ != "call_expression" {
			return
		}
		fn := n.ChildByFieldName("function", lang)
		if fn == nil {
			return
		}
		switch fn.Text(f.Source) {
		case "import", "require", "require.resolve":
			site := syntax.NodeSpan(n)
			args := arguments[site]
			if len(args) != 1 {
				return
			}
			arg := args[0]
			imp := addModuleImport(f, syntax.NodeAtExactRange(n, arg.StartByte, arg.EndByte), lang)
			if fn.Type(lang) == "import" && !imp.Dynamic {
				if d.dynamicImports == nil {
					d.dynamicImports = make(map[Span]int)
				}
				d.dynamicImports[site] = len(f.Imports) - 1
			}
		}
	})
}

func (Dialect) Parameters(n *gts.Node, lang *gts.Language, signatures []canopy.SignatureFact) ([]*gts.Node, []syntax.ParameterExpression, bool) {
	return nil, nil, false
}
func (Dialect) Self(f *Facts, tree *gts.Tree, owner int, receiver string, signatures []canopy.SignatureFact) bool {
	// TypeScript binds the receiver at the use. A lexical class hint
	// would revive a blocked or explicitly unknown receiver.
	return f.Language == "javascript" && receiver == "this"
}
func (d *Dialect) UnownedBodies() []Span { return d.unowned }

func recordExport(f *Facts, name, local string, span, nameSpan ir.Span, typeOnly bool) {
	for _, e := range f.ExportItems {
		if e.Name == name && e.Span == span {
			return
		}
	}
	f.ExportItems = append(f.ExportItems, ir.ExportItem{Name: name, Local: local, Span: span, NameSpan: nameSpan, TypeOnly: typeOnly})
}
