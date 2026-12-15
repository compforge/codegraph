package python

import (
	"github.com/compforge/codegraph/internal/analysis"
	"github.com/compforge/codegraph/internal/language/syntax"
	gts "github.com/odvcencio/gotreesitter"
	canopy "m31labs.dev/canopy/pkg/facts"
)

func (d Dialect) Lexical(f *Facts, tree *gts.Tree, facts canopy.FactSet) *analysis.SymbolTable {
	l := analysis.NewSymbolTable(len(f.Source))
	lang := tree.Language()
	typedParameters := make(map[uint32]canopy.ParameterFact)
	for _, signature := range facts.Signatures {
		for _, p := range signature.Parameters {
			if p.Type != "" && !p.Variadic {
				typedParameters[p.NameStartByte] = p
			}
		}
	}
	// Python directives select storage for the entire block. Resolve
	// nonlocal names after traversal, including later enclosing definitions.
	directives := map[int]map[string]string{}
	var bind func(*gts.Node, *gts.Node, int, string)
	bind = func(n, owner *gts.Node, scope int, kind string) {
		if n == nil {
			return
		}
		switch n.Type(lang) {
		case "identifier":
			if kind == "parameter" {
				if p, ok := typedParameters[n.StartByte()]; ok {
					if hint, ok := parameterReceiver(p, owner, lang, f.Source); ok {
						if f.Values == nil {
							f.Values = &analysis.ValueFlow{Values: map[analysis.Span]analysis.ValueExpr{}}
						}
						f.Values.Values[hint.Annotation] = analysis.ValueExpr{Op: analysis.NamedType, Input: hint.Annotation, Name: hint.ReceiverType, Qualifier: hint.Module}
						l.Add(analysis.Binding{Name: p.Name, Kind: kind, Scope: scope, Target: -1, Span: syntax.NodeSpan(owner), NameSite: syntax.NodeSpan(n), Hints: []analysis.CallTarget{hint}})
						return
					}
				}
			}
			if kind == "local" {
				if directives[scope][n.Text(f.Source)] != "" {
					return
				}
				bindings := l.Lookup(n.Text(f.Source), syntax.NodeSpan(n))
				if len(bindings) == 1 && bindings[0].Scope == scope && bindings[0].Kind == "local" && bindings[0].Target >= 0 {
					return
				}
			}
			syntax.AddLexicalBinding(l, f, tree, scope, n, owner, kind, nil)
			return
		case "attribute", "subscript":
			return
		}
		for i := 0; i < n.NamedChildCount(); i++ {
			bind(n.NamedChild(i), owner, scope, kind)
		}
	}
	var visit func(*gts.Node, int)
	visit = func(n *gts.Node, scope int) {
		typ := n.Type(lang)
		if typ == "function_definition" || typ == "class_definition" || typ == "lambda" {
			bind(n.ChildByFieldName("name", lang), n, scope, "declaration")
			body := n.ChildByFieldName("body", lang)
			if body == nil {
				return
			}
			parent := scope
			if typ != "class_definition" && l.Scopes[parent].Kind == "class" {
				parent = l.Scopes[parent].Parent
			}
			kind := "function"
			if typ == "class_definition" {
				kind = "class"
			}
			inner := l.AddScope(syntax.NodeSpan(body), parent, kind)
			if params := n.ChildByFieldName("parameters", lang); params != nil {
				names, expressions, _ := d.Parameters(params, lang, facts.Signatures)
				for _, id := range names {
					owner := id
					for i := 0; i < params.NamedChildCount(); i++ {
						c := params.NamedChild(i)
						if syntax.NodeContains(c, id) {
							owner = c
							break
						}
					}
					bind(id, owner, inner, "parameter")
				}
				for _, expr := range expressions {
					visit(expr.Node, scope)
				}
			}
			for i := 0; i < n.NamedChildCount(); i++ {
				c := n.NamedChild(i)
				if c == body {
					visit(c, inner)
				} else if c != n.ChildByFieldName("parameters", lang) && c != n.ChildByFieldName("name", lang) {
					visit(c, scope)
				}
			}
			return
		}
		switch typ {
		case "list_comprehension", "dictionary_comprehension", "set_comprehension", "generator_expression":
			scope = l.AddScope(syntax.NodeSpan(n), scope, "comprehension")
		case "assignment", "augmented_assignment", "named_expression":
			bind(n.ChildByFieldName("left", lang), n, scope, "local")
			bind(n.ChildByFieldName("name", lang), n, scope, "local")
		case "for_statement", "for_in_clause":
			bind(n.ChildByFieldName("left", lang), n, scope, "local")
		case "as_pattern":
			bind(n.ChildByFieldName("alias", lang), n, scope, "local")
		case "global_statement", "nonlocal_statement":
			if scope > 0 && directives[scope] == nil {
				directives[scope] = map[string]string{}
			}
			for i := 0; i < n.NamedChildCount(); i++ {
				id := n.NamedChild(i)
				l.MarkSyntax(syntax.NodeSpan(id))
				if scope > 0 {
					directives[scope][id.Text(f.Source)] = typ
				}
			}
			return
		case "delete_statement":
			for i := 0; i < n.NamedChildCount(); i++ {
				bind(n.NamedChild(i), n, scope, "redirect")
			}
		case "import_statement", "import_from_statement":
			return
		}
		for i := 0; i < n.NamedChildCount(); i++ {
			visit(n.NamedChild(i), scope)
		}
	}
	visit(tree.RootNode(), 0)
	syntax.AddLexicalImports(l, f)
	if len(directives) == 0 {
		return l
	}
	local := map[int]map[string]bool{}
	for _, b := range l.Bindings {
		if l.Scopes[b.Scope].Kind == "function" {
			if local[b.Scope] == nil {
				local[b.Scope] = map[string]bool{}
			}
			local[b.Scope][b.Name] = true
		}
	}
	for scope, names := range directives {
		for name, directive := range names {
			dest := 0
			if directive == "nonlocal_statement" {
				dest = -1
				for i := l.Scopes[scope].Parent; i > 0; i = l.Scopes[i].Parent {
					if directives[i][name] == "global_statement" {
						break
					}
					if local[i][name] {
						dest = i
						break
					}
				}
			}
			l.Redirect(scope, name, dest)
		}
	}
	return l
}
