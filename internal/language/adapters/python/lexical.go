package python

import (
	gts "github.com/odvcencio/gotreesitter"
	canopy "m31labs.dev/canopy/pkg/facts"

	"github.com/compforge/codegraph/internal/frontend/syntax"
	"github.com/compforge/codegraph/internal/ir"
)

func (d *Dialect) CollectScopes(f *Facts, tree *gts.Tree, facts canopy.FactSet, l *ir.ScopeFacts) {
	lang := tree.Language()
	typedParameters := make(map[uint32]canopy.ParameterFact)
	for _, signature := range facts.Signatures {
		for _, p := range signature.Parameters {
			if p.Type != "" && !p.Variadic {
				typedParameters[p.NameStartByte] = p
			}
		}
	}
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
						valueFlow(f).Values[hint.Annotation] = ir.ValueExpr{Op: ir.NamedType, Input: hint.Annotation, Name: hint.ReceiverType, Qualifier: hint.Module}
						l.Add(ir.Binding{Name: p.Name, Kind: kind, Scope: scope, Target: -1, Span: syntax.NodeSpan(owner), NameSite: syntax.NodeSpan(n), Hints: []ir.CallTarget{hint}})
						return
					}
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
		if outer := l.Scopes[scope].OuterExpression; outer.End > 0 && outer == syntax.NodeSpan(n) {
			scope = l.Scopes[scope].Parent
		}
		typ := n.Type(lang)
		if typ == "function_definition" || typ == "class_definition" || typ == "lambda" {
			bind(n.ChildByFieldName("name", lang), n, scope, "declaration")
			body := n.ChildByFieldName("body", lang)
			if body == nil {
				return
			}
			if typ == "lambda" {
				d.lambdaBodies = append(d.lambdaBodies, syntax.NodeSpan(body))
			}
			kind := "function"
			if typ == "class_definition" {
				kind = "class"
			}
			inner := l.AddScope(syntax.NodeSpan(body), scope, kind)
			if block := d.blocks[int(n.StartByte())]; block != nil && kind == "function" {
				if d.scopes == nil {
					d.scopes = compilerScopes{}
				}
				d.scopes[inner] = block
			}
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
			kind := "comprehension"
			if typ == "generator_expression" {
				kind = "generator"
			}
			scope = l.AddScope(syntax.NodeSpan(n), scope, kind)
			for i := 0; i < n.NamedChildCount(); i++ {
				clause := n.NamedChild(i)
				if clause.Type(lang) == "for_in_clause" {
					l.Scopes[scope].OuterExpression = syntax.NodeSpan(clause.ChildByFieldName("right", lang))
					break
				}
			}
		case "assignment", "augmented_assignment":
			bind(n.ChildByFieldName("left", lang), n, scope, "local")
		case "named_expression":
			name, value := n.ChildByFieldName("name", lang), n.ChildByFieldName("value", lang)
			bind(name, n, scope, typ)
			if name != nil && value != nil && value.Type(lang) == "identifier" {
				if d.namedValues == nil {
					d.namedValues = make(map[Span]Span)
				}
				d.namedValues[syntax.NodeSpan(name)] = syntax.NodeSpan(value)
			}
		case "for_statement", "for_in_clause":
			bind(n.ChildByFieldName("left", lang), n, scope, "local")
		case "as_pattern":
			bind(n.ChildByFieldName("alias", lang), n, scope, "local")
		case "global_statement", "nonlocal_statement":
			for i := 0; i < n.NamedChildCount(); i++ {
				id := n.NamedChild(i)
				if id.Type(lang) == "identifier" {
					l.Add(ir.Binding{Name: id.Text(f.Source), Scope: scope, Kind: typ, NameSite: syntax.NodeSpan(id), Span: syntax.NodeSpan(n), Target: -1})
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
}
