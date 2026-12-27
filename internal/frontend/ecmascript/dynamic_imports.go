package ecmascript

import (
	"github.com/buke/typescript-go-internal/v7/pkg/ast"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

func (m *moduleSyntax) importCall(f *Facts, n *ast.Node) {
	args := n.Arguments()
	if !ast.IsImportCall(n) {
		if ast.IsRequireCall(n, false) || len(args) == 1 && memberOf(n.Expression(), "require", "resolve") {
			m.addImport(f, args[0])
		}
		return
	}
	if len(args) == 0 || len(args) > 2 {
		return
	}
	if imp := m.addImport(f, args[0]); imp.Form != ir.FormDynamic {
		if m.dynamicImports == nil {
			m.dynamicImports = map[*ast.Node]int{}
		}
		m.dynamicImports[n] = len(f.Imports) - 1
	}
}

func memberOf(n *ast.Node, object, property string) bool {
	return ast.IsPropertyAccessExpression(n) && ast.IsIdentifier(n.Expression()) && n.Expression().Text() == object && n.Name().Text() == property
}

// +spec=Only a statically selected key reads an awaited namespace export.
// The destructured local keeps its own lexical identity.
// +link=component://docs/frontend/README.md
func (m *moduleSyntax) bindDynamicImports(f *Facts) {
	if len(m.dynamicImports) == 0 {
		return
	}
	namespaces := map[Span]int{}
	bind := func(pattern *ast.Node, i int) {
		if ast.IsIdentifier(pattern) {
			namespaces[m.span(pattern)] = i
			return
		}
		if !ast.IsObjectBindingPattern(pattern) {
			return
		}
		imp := &f.Imports[i]
		for _, item := range pattern.Elements() {
			binding := item.AsBindingElement()
			key := item.PropertyNameOrName()
			if binding.DotDotDotToken != nil || binding.Initializer != nil || !ast.IsIdentifier(item.Name()) || !ast.IsIdentifier(key) {
				continue
			}
			at := m.span(key)
			f.Lexical.AddInlineImport(at, i, len(imp.Bindings))
			imp.Bindings = append(imp.Bindings, ir.ImportBinding{Form: ir.FormNamed, Name: key.Text(), NameSpan: at, Span: at})
		}
	}
	for _, decl := range m.constants {
		value, pattern := decl.Initializer(), decl.Name()
		if ast.IsIdentifier(value) {
			visible := f.Lexical.Lookup(value.Text(), m.span(value))
			if len(visible) == 1 {
				if i, ok := namespaces[visible[0].NameSite]; ok {
					bind(pattern, i)
				}
			}
			continue
		}
		if !ast.IsAwaitExpression(value) {
			continue
		}
		call := ast.SkipParentheses(value.Expression())
		if i, ok := m.dynamicImports[call]; ok {
			bind(pattern, i)
			continue
		}
		if !ast.IsArrayBindingPattern(pattern) || !ast.IsCallExpression(call) || !memberOf(call.Expression(), "Promise", "all") {
			continue
		}
		args := call.AsCallExpression().Arguments.Nodes
		if len(args) != 1 || !ast.IsArrayLiteralExpression(args[0]) || len(f.Lexical.LookupIn("Promise", m.span(call.Expression().Expression()), ir.ValueSpace)) != 0 {
			continue
		}
		// SDK element lists preserve holes. A spread invalidates later positions.
		items := args[0].Elements()
		for k, dest := range pattern.Elements() {
			if k >= len(items) || ast.IsSpreadElement(items[k]) {
				break
			}
			if dest.Name() == nil {
				continue
			}
			if dest.AsBindingElement().DotDotDotToken != nil {
				break
			}
			if i, ok := m.dynamicImports[ast.SkipParentheses(items[k])]; ok && dest.Initializer() == nil {
				bind(dest.Name(), i)
			}
		}
	}
}
