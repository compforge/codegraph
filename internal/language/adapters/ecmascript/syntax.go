package ecmascript

import (
	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/binder"
	"github.com/buke/typescript-go-internal/v7/pkg/scanner"

	"github.com/compforge/codegraph/internal/ir"
)

// moduleSyntax lives for one extraction. Use SDK identities within the file
// and UTF-8 spans when crossing into the shared declaration and scope tables.
type moduleSyntax struct {
	file           *ast.SourceFile
	declarations   map[Span]int
	namespaces     []*ast.Node
	dynamicImports map[*ast.Node]int
	constants      []*ast.Node
}

func (m *moduleSyntax) span(n *ast.Node) Span {
	return Span{Start: scanner.GetTokenPosOfNode(n, m.file, false), End: n.End()}
}

func (m *moduleSyntax) projectModule(f *Facts) {
	m.declarations = make(map[Span]int, len(f.Declarations))
	for i, d := range f.Declarations {
		m.declarations[d.NameSpan] = i
	}
	var interfaces []*ast.Node
	var visit ast.Visitor
	visit = func(n *ast.Node) bool {
		switch n.Kind {
		case ast.KindImportDeclaration, ast.KindImportEqualsDeclaration, ast.KindExportDeclaration:
			m.staticItems(f, n)
		case ast.KindImportType:
			m.typeImport(f, n)
		case ast.KindCallExpression:
			m.importCall(f, n)
		case ast.KindVariableDeclaration:
			if ast.IsVarConst(n) && n.Initializer() != nil {
				m.constants = append(m.constants, n)
			}
		case ast.KindInterfaceDeclaration:
			interfaces = append(interfaces, n)
		case ast.KindModuleDeclaration:
			m.namespaces = append(m.namespaces, n)
		}
		if ast.IsExportAssignment(n) || ast.HasSyntacticModifier(n, ast.ModifierFlagsExport) {
			m.declarationExport(f, n)
		}
		return n.ForEachChild(visit)
	}
	m.file.ForEachChild(visit)
	if len(interfaces) > 1 {
		m.mergeInterfaces(f, interfaces)
	}
}

// +spec=Only the file binder can establish a shared interface symbol.
// +link=component://docs/languages.md
func (m *moduleSyntax) mergeInterfaces(f *Facts, nodes []*ast.Node) {
	binder.BindSourceFile(m.file)
	seen := map[*ast.Symbol]bool{}
	for _, n := range nodes {
		s := n.Symbol()
		if s == nil || len(s.Declarations()) < 2 || seen[s] {
			continue
		}
		seen[s] = true
		var group []int
		for _, d := range s.Declarations() {
			if ast.IsInterfaceDeclaration(d) {
				if i, ok := m.declarations[m.span(d.Name())]; ok && f.Declarations[i].Kind == "interface" {
					group = append(group, i)
				}
			}
		}
		if len(group) > 1 {
			f.DeclarationGroups = append(f.DeclarationGroups, group)
		}
	}
}

func (m *moduleSyntax) addImport(f *Facts, n *ast.Node) *ir.Import {
	imp := ir.Import{Span: m.span(n), Form: ir.FormSideEffect}
	if ast.IsStringLiteralLike(n) {
		imp.Path = n.Text()
	} else {
		imp.Path = m.file.Text()[imp.Start:imp.End]
		imp.Form = ir.FormDynamic
		f.Issues = append(f.Issues, ir.Issue{Code: "dynamic_import", Message: "import target is not a string literal", Subject: "relations", Relation: "imports", Span: imp.Span})
	}
	f.Imports = append(f.Imports, imp)
	return &f.Imports[len(f.Imports)-1]
}

// +spec=An inline type import selects an export at this use only. It introduces no name in the enclosing scope.
// +link=component://docs/languages.md
func (m *moduleSyntax) typeImport(f *Facts, n *ast.Node) {
	t := n.AsImportTypeNode()
	source := t.Argument
	if ast.IsLiteralTypeNode(source) {
		source = source.AsLiteralTypeNode().Literal
	}
	imp := m.addImport(f, source)
	b := ir.ImportBinding{Form: ir.FormNamed, TypeOnly: true, Span: m.span(n)}
	if q := t.Qualifier; q != nil && ast.IsIdentifier(q) {
		b.Name, b.NameSpan = q.Text(), m.span(q)
		imp.Names = []string{b.Name}
	} else {
		b.Form = ir.FormNamespace
		if q != nil {
			// None of the qualifier segments can name a local declaration.
			at := m.span(q)
			f.Issues = append(f.Issues, ir.Issue{Code: "unsupported_import_qualifier", Subject: "relations", Relation: "uses_type", Span: at, Message: m.file.Text()[at.Start:at.End]})
			for ast.IsQualifiedName(q) {
				f.RecordLocal(m.span(q.AsQualifiedName().Right), -1)
				q = q.AsQualifiedName().Left
			}
			f.RecordLocal(m.span(q), -1)
		}
	}
	imp.Bindings = []ir.ImportBinding{b}
}

// staticItems projects a single clause. Each binding retains both its own
// spelling and the enclosing statement used for lexical scope.
func (m *moduleSyntax) staticItems(f *Facts, stmt *ast.Node) {
	span := m.span(stmt)
	var imp *ir.Import
	if source := ast.GetExternalModuleName(stmt); source != nil {
		imp = m.addImport(f, source)
	}
	var items *ast.Node
	switch stmt.Kind {
	case ast.KindImportEqualsDeclaration:
		if imp != nil {
			name := m.span(stmt.Name())
			imp.Bindings = []ir.ImportBinding{{Span: span, NameSpan: name, ItemSpan: Span{Start: name.Start, End: stmt.AsImportEqualsDeclaration().ModuleReference.End()}, Form: ir.FormNamespace, Local: stmt.Name().Text(), TypeOnly: stmt.IsTypeOnly()}}
		}
		return
	case ast.KindImportDeclaration:
		clause := stmt.ImportClause()
		if clause == nil {
			return
		}
		if name := clause.Name(); name != nil {
			at := m.span(name)
			imp.Bindings = append(imp.Bindings, ir.ImportBinding{Span: span, NameSpan: at, ItemSpan: at, Form: ir.FormDefault, Name: "default", Local: name.Text(), TypeOnly: clause.IsTypeOnly()})
		}
		items = clause.AsImportClause().NamedBindings
		if items == nil {
			return
		}
	case ast.KindExportDeclaration:
		items = stmt.AsExportDeclaration().ExportClause
		if items == nil {
			// The wildcard has no AST node. Ask the SDK scanner for its token.
			star := scanner.GetRangeOfTokenAtPosition(m.file, span.Start+len("export"))
			if stmt.IsTypeOnly() {
				star = scanner.GetRangeOfTokenAtPosition(m.file, star.End())
			}
			at := Span{Start: star.Pos(), End: star.End()}
			imp.Bindings = []ir.ImportBinding{{Span: span, ItemSpan: at, NameSpan: at, Form: ir.FormWildcard, Name: "*", Local: "*", ReExport: true, TypeOnly: stmt.IsTypeOnly()}}
			return
		}
	}
	reExport := ast.IsExportDeclaration(stmt)
	if ast.IsNamespaceImport(items) || ast.IsNamespaceExport(items) {
		b := ir.ImportBinding{Span: span, ItemSpan: m.span(items), NameSpan: m.span(items.Name()), Local: items.Name().Text(), Form: ir.FormNamespace, ReExport: reExport, TypeOnly: ast.IsTypeOnlyImportOrExportDeclaration(items)}
		if reExport {
			b.Name = "*"
		}
		imp.Bindings = append(imp.Bindings, b)
		return
	}
	wholeModule := imp != nil && len(imp.Bindings) > 0
	for _, item := range items.Elements() {
		name, alias := item.PropertyNameOrName().Text(), item.Name().Text()
		only := ast.IsTypeOnlyImportOrExportDeclaration(item)
		if imp == nil {
			recordExport(f, ir.FormNamed, alias, name, m.span(item), m.span(item.Name()), only)
			continue
		}
		imp.Bindings = append(imp.Bindings, ir.ImportBinding{Span: span, ItemSpan: m.span(item), NameSpan: m.span(item.Name()), Form: ir.FormNamed, Name: name, Local: alias, ReExport: reExport, TypeOnly: only})
		if !wholeModule {
			imp.Names = append(imp.Names, name)
		}
	}
}

func (m *moduleSyntax) declarationExport(f *Facts, n *ast.Node) {
	span := m.span(n)
	isDefault := ast.IsExportAssignment(n) || ast.HasSyntacticModifier(n, ast.ModifierFlagsDefault)
	// Match the declared token, never a declaration contained in an initializer.
	publish := func(site Span) bool {
		i, ok := m.declarations[site]
		if !ok {
			return false
		}
		decl := f.Declarations[i]
		form, name := ir.FormNamed, decl.Name
		if isDefault {
			form, name = ir.FormDefault, "default"
		}
		recordExport(f, form, name, decl.Name, span, decl.NameSpan, false)
		return true
	}
	switch {
	case ast.IsVariableStatement(n):
		for _, d := range n.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			if ast.IsIdentifier(d.Name()) {
				publish(m.span(d.Name()))
			}
		}
		return
	case ast.IsExportAssignment(n):
		a := n.AsExportAssignment()
		if a.IsExportEquals {
			return
		}
		value := ast.SkipParentheses(a.Expression)
		if ast.IsIdentifier(value) {
			recordExport(f, ir.FormDefault, "default", value.Text(), span, m.span(value), false)
			return
		}
		if i, ok := f.Values.FunctionLiterals[m.span(value)]; ok {
			publish(f.Declarations[i].NameSpan)
			return
		}
	case n.Name() != nil:
		if publish(m.span(n.Name())) {
			return
		}
	case ast.IsFunctionDeclaration(n):
		// Anonymous default functions are retained at the function keyword.
		keyword := scanner.GetRangeOfTokenAtPosition(m.file, n.Modifiers().End())
		if publish(Span{Start: keyword.Pos(), End: keyword.End()}) {
			return
		}
	}
	if isDefault {
		recordExport(f, ir.FormDefault, "default", "", span, Span{}, false)
		f.Issues = append(f.Issues, ir.Issue{Code: "unresolved_export", Message: "default expression has no retained declaration", Subject: "relations", Relation: "exports", Span: span})
	}
}
