package ecmascript

import (
	gts "github.com/odvcencio/gotreesitter"
	canopy "m31labs.dev/canopy/pkg/facts"

	"github.com/compforge/codegraph/internal/frontend/syntax"
	"github.com/compforge/codegraph/internal/ir"
)

// Declarations and assignments select the same pattern targets. Computed
// keys and default expressions can read names without binding them.
func patternTargets(n *gts.Node, lang *gts.Language, visit func(*gts.Node)) {
	if n == nil {
		return
	}
	switch n.Type(lang) {
	case "identifier", "undefined", "type_identifier", "shorthand_property_identifier_pattern", "member_expression", "subscript_expression":
		visit(n)
	case "pair_pattern":
		patternTargets(n.ChildByFieldName("value", lang), lang, visit)
	case "assignment_pattern", "object_assignment_pattern":
		patternTargets(n.ChildByFieldName("left", lang), lang, visit)
	default:
		for i := 0; i < n.NamedChildCount(); i++ {
			patternTargets(n.NamedChild(i), lang, visit)
		}
	}
}

func (d *Dialect) CollectScopes(f *Facts, tree *gts.Tree, facts canopy.FactSet, l *ir.ScopeFacts) {
	lang := tree.Language()
	constructors := make(map[syntax.Span]canopy.CallRef)
	for _, ref := range facts.Calls {
		if ref.Kind == "constructor" {
			constructors[syntax.Span{Start: int(ref.StartByte), End: int(ref.EndByte)}] = ref
		}
	}
	pattern := func(n, owner *gts.Node, scope int, kind string) {
		patternTargets(n, lang, func(name *gts.Node) {
			syntax.AddLexicalBinding(l, f, tree, scope, name, owner, kind, constructors)
		})
	}
	var visit func(*gts.Node, int)
	visit = func(n *gts.Node, scope int) {
		typ := n.Type(lang)
		if params := n.ChildByFieldName("type_parameters", lang); params != nil {
			owner := syntax.NodeSpan(params)
			if name := n.ChildByFieldName("name", lang); name != nil {
				owner = syntax.NodeSpan(name)
			}
			slot := 0
			for i := 0; i < params.NamedChildCount(); i++ {
				if id := params.NamedChild(i).ChildByFieldName("name", lang); id != nil {
					l.AddTypeParameter(id.Text(f.Source), syntax.NodeSpan(n), syntax.NodeSpan(id), ir.TypeParameter{Owner: ir.SourceLocation{Path: f.Path, Span: owner}, Slot: slot})
					slot++
				}
			}
		}
		switch typ {
		case "function_declaration", "generator_function_declaration", "class_declaration", "interface_declaration", "enum_declaration", "type_alias_declaration", "internal_module":
			pattern(n.ChildByFieldName("name", lang), n, scope, typ)
		}
		switch typ {
		case "function_declaration", "generator_function_declaration", "function_expression", "generator_function", "arrow_function", "method_definition":
			scope = l.AddScope(syntax.NodeSpan(n), scope, "function")
			if typ == "function_expression" || typ == "generator_function" {
				pattern(n.ChildByFieldName("name", lang), n, scope, "declaration")
			}
			pattern(n.ChildByFieldName("parameter", lang), n, scope, "parameter")
		case "method_signature", "function_type", "call_signature", "construct_signature", "constructor_type", "function_signature", "abstract_method_signature":
			// +spec=Signature parameters are local to the type and never
			// enter the enclosing function as initialized runtime values.
			// +link=component://docs/languages.md#可见性与类型关系
			scope = l.AddScope(syntax.NodeSpan(n), scope, "signature")
		case "internal_module":
			scope = l.AddScope(syntax.NodeSpan(n), scope, "namespace")
		case "class_declaration", "class":
			scope = l.AddScope(syntax.NodeSpan(n), scope, "class")
		case "class_static_block":
			scope = l.AddScope(syntax.NodeSpan(n), scope, "static")
		case "statement_block", "for_in_statement", "for_statement", "catch_clause", "switch_body":
			scope = l.AddScope(syntax.NodeSpan(n), scope, "block")
		}
		switch typ {
		case "variable_declaration", "lexical_declaration":
			binding := "local"
			if typ == "variable_declaration" {
				binding = "var"
			}
			kind := n.ChildByFieldName("kind", lang)
			track := len(d.dynamicImports) > 0 && kind != nil && kind.Text(f.Source) == "const"
			for i := 0; i < n.NamedChildCount(); i++ {
				c := n.NamedChild(i)
				if c.Type(lang) == "variable_declarator" {
					if track {
						d.constants = append(d.constants, c)
					}
					if bindings := d.patterns[syntax.NodeSpan(c)]; len(bindings) != 0 {
						for _, site := range bindings {
							name := syntax.NodeAtExactRange(c, uint32(site.Start), uint32(site.End))
							syntax.AddLexicalBinding(l, f, tree, scope, name, c, binding, constructors)
						}
					} else {
						pattern(c.ChildByFieldName("name", lang), c, scope, binding)
					}
				}
			}
		case "index_signature":
			if name := n.ChildByFieldName("name", lang); name != nil {
				l.MarkSyntax(syntax.NodeSpan(name))
			}
		case "formal_parameters":
			params, complete := syntax.SignatureParameters(facts.Signatures, n, lang)
			for i := 0; i < n.NamedChildCount(); i++ {
				c := n.NamedChild(i)
				if complete && len(params) == n.NamedChildCount() && params[i].Name != "" {
					p := params[i]
					if name := syntax.NodeAtExactRange(c, p.NameStartByte, p.NameEndByte); name != nil {
						pattern(name, c, scope, "parameter")
						continue
					}
				}
				// +spec=A destructured parameter shadows outer names even when the
				// parameter wrapper and its pattern share the same byte range.
				// +link=component://docs/languages.md#javascript--typescript--tsx
				name := c
				if c.Type(lang) == "required_parameter" || c.Type(lang) == "optional_parameter" {
					name = c.ChildByFieldName("pattern", lang)
					if name == nil {
						name = c.ChildByFieldName("name", lang)
					}
				}
				pattern(name, c, scope, "parameter")
			}
		case "for_in_statement":
			if kind := n.ChildByFieldName("kind", lang); kind != nil {
				binding := "local"
				if kind.Text(f.Source) == "var" {
					binding = "var"
				}
				name := n.ChildByFieldName("left", lang)
				pattern(name, name, scope, binding)
			}
		case "catch_clause":
			name := n.ChildByFieldName("parameter", lang)
			if name != nil {
				pattern(name, name, scope, "parameter")
				if annotation := n.ChildByFieldName("type", lang); annotation != nil {
					for i := range f.Declarations {
						d := &f.Declarations[i]
						if d.Span == syntax.NodeSpan(name) {
							d.End = int(annotation.EndByte())
						}
					}
				}
			}
		}
		if typ == "method_definition" {
			for i := 0; i < n.NamedChildCount(); i++ {
				c := n.NamedChild(i)
				if c.Type(lang) == "formal_parameters" || c.Type(lang) == "type_parameters" {
					break
				}
				if c.Type(lang) == "property_identifier" {
					l.MarkSyntax(syntax.NodeSpan(c))
				}
			}
		}
		if typ == "import_statement" {
			return
		}
		for i := 0; i < n.NamedChildCount(); i++ {
			visit(n.NamedChild(i), scope)
		}
	}
	visit(tree.RootNode(), 0)
}
