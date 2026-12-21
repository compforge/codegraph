package ecmascript

import (
	gts "github.com/odvcencio/gotreesitter"
	canopy "m31labs.dev/canopy/pkg/facts"

	"github.com/compforge/codegraph/internal/frontend/syntax"
	"github.com/compforge/codegraph/internal/ir"
)

// Each extraction keeps these indexes only until lexical binding.
type Dialect struct {
	moduleSyntax
	patterns map[Span][]Span
	unowned  []Span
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
	d.projectModule(f)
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
