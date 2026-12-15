package ecmascript

import (
	"github.com/compforge/codegraph/internal/analysis"
	"github.com/compforge/codegraph/internal/language/syntax"
	gts "github.com/odvcencio/gotreesitter"
)

// +spec=Value flow uses the written annotation site, never the scope of a subsequent selector.
// +link=component://docs/languages.md
func extractValues(f *Facts, tree *gts.Tree, facts gts.FactSet) {
	if f.Language == "javascript" {
		return
	}
	lang, root := tree.Language(), tree.RootNode()
	flow := &analysis.ValueFlow{
		Values: map[Span]analysis.ValueExpr{}, Results: map[Span]analysis.ValueExpr{}, Receivers: map[Span]Span{},
		ObjectAliases: map[Span]bool{}, Static: map[Span]bool{},
	}
	f.Values = flow
	annotation := func(n *gts.Node) analysis.ValueExpr {
		var v analysis.ValueExpr
		for n != nil {
			switch n.Type(lang) {
			case "array_type":
				v.Arrays++
			case "type_annotation", "parenthesized_type":
			case "type_identifier":
				v.Op, v.Name, v.Input = analysis.NamedType, n.Text(f.Source), syntax.NodeSpan(n)
				return v
			case "nested_type_identifier":
				module, name := n.ChildByFieldName("module", lang), n.ChildByFieldName("name", lang)
				if module != nil && module.Type(lang) == "identifier" && name != nil {
					v.Op, v.Name, v.Qualifier, v.Input = analysis.NamedType, name.Text(f.Source), module.Text(f.Source), syntax.NodeSpan(n)
				}
				return v
			default:
				return v
			}
			if n.NamedChildCount() != 1 {
				break
			}
			n = n.NamedChild(0)
		}
		return v
	}
	for _, s := range facts.Signatures {
		for _, p := range s.Parameters {
			if p.Type != "" && p.Name != "" && !p.Variadic {
				at := Span{Start: int(p.NameStartByte), End: int(p.NameEndByte)}
				flow.Values[at] = annotation(syntax.NodeAtExactRange(root, p.TypeStartByte, p.TypeEndByte))
			}
		}
		if len(s.Results) == 1 && s.Name != "" {
			r := s.Results[0]
			at := Span{Start: int(s.NameStartByte), End: int(s.NameEndByte)}
			flow.Results[at] = annotation(syntax.NodeAtExactRange(root, r.TypeStartByte, r.TypeEndByte))
		}
	}
	operand := func(n *gts.Node) Span {
		span := syntax.NodeSpan(n)
		if n != nil && n.Type(lang) == "identifier" {
			flow.Values[span] = analysis.ValueExpr{Op: analysis.ValueName, Name: n.Text(f.Source)}
		}
		return span
	}
	syntax.Walk(root, func(n *gts.Node) {
		span := syntax.NodeSpan(n)
		field := func(key string) *gts.Node { return n.ChildByFieldName(key, lang) }
		switch n.Type(lang) {
		case "type_alias_declaration":
			// A union's nested declarations are alternatives, not direct members.
			if value := field("value"); value != nil && value.Type(lang) == "object_type" {
				flow.ObjectAliases[syntax.NodeSpan(field("name"))] = true
			}
		case "variable_declarator", "property_signature", "public_field_definition":
			// Temporary adapter for declaration type ranges pending gotreesitter #2106.
			// Drop this field lookup once DeclarationFact supplies TypeStart/EndByte.
			name := field("name")
			if name == nil || (name.Type(lang) != "identifier" && name.Type(lang) != "property_identifier") {
				return
			}
			if n.Type(lang) == "public_field_definition" {
				for i := 0; i < n.ChildCount(); i++ {
					if n.Child(i).Type(lang) == "static" {
						flow.Static[syntax.NodeSpan(name)] = true
					}
				}
			}
			if t := field("type"); t != nil {
				flow.Values[syntax.NodeSpan(name)] = annotation(t)
			}
		case "lexical_declaration":
			if k := field("kind"); k != nil && k.Text(f.Source) == "const" {
				for i := 0; i < n.NamedChildCount(); i++ {
					d := n.NamedChild(i)
					name, value := d.ChildByFieldName("name", lang), d.ChildByFieldName("value", lang)
					if name != nil && name.Type(lang) == "identifier" && value != nil {
						flow.Values[syntax.NodeSpan(name)] = analysis.ValueExpr{Op: analysis.AliasValue, Input: operand(value)}
					}
				}
			}
		case "parenthesized_expression", "non_null_expression":
			if n.NamedChildCount() == 1 {
				flow.Values[span] = analysis.ValueExpr{Op: analysis.AliasValue, Input: operand(n.NamedChild(0))}
			}
		case "call_expression":
			if fn := field("function"); fn != nil && fn.Type(lang) == "identifier" {
				flow.Values[span] = analysis.ValueExpr{Op: analysis.CallResult, Name: fn.Text(f.Source), Input: syntax.NodeSpan(fn)}
			}
		case "member_expression":
			recv, prop := field("object"), field("property")
			if recv != nil && prop != nil && prop.Type(lang) == "property_identifier" {
				flow.Receivers[syntax.NodeSpan(prop)] = syntax.NodeSpan(recv)
				flow.Values[span] = analysis.ValueExpr{Op: analysis.MemberValue, Input: operand(recv), Name: prop.Text(f.Source)}
			}
		case "subscript_expression":
			if idx := field("index"); idx != nil && idx.Type(lang) == "number" {
				flow.Values[span] = analysis.ValueExpr{Op: analysis.ElementValue, Input: operand(field("object"))}
			}
		}
	})
}
