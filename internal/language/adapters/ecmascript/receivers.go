package ecmascript

import (
	"github.com/compforge/codegraph/internal/language/syntax"
	"github.com/compforge/codegraph/internal/semantic"
	gts "github.com/odvcencio/gotreesitter"
	canopy "m31labs.dev/canopy/pkg/facts"
)

// +spec=Arrows inherit the enclosing receiver. Ordinary nested functions
// and object methods start a new receiver scope.
// +link=component://docs/languages.md#javascript--typescript--tsx
func classReceiver(n *gts.Node, lang *gts.Language) (semantic.ValueExpr, bool) {
	for p := n.Parent(); p != nil; p = p.Parent() {
		switch p.Type(lang) {
		case "function_expression", "function_declaration", "generator_function", "generator_function_declaration", "class", "class_declaration", "class_static_block":
			return semantic.ValueExpr{}, false
		case "method_definition", "public_field_definition":
			body := p.Parent()
			if body == nil || body.Type(lang) != "class_body" || body.Parent() == nil {
				return semantic.ValueExpr{}, false
			}
			name := body.Parent().ChildByFieldName("name", lang)
			if name == nil {
				return semantic.ValueExpr{}, false
			}
			expr := semantic.ValueExpr{Op: semantic.ReceiverValue, Input: syntax.NodeSpan(name)}
			for i := 0; i < p.ChildCount(); i++ {
				if p.Child(i).Type(lang) == "static" {
					expr.Layers = []semantic.TypeLayer{semantic.ClassValueLayer}
					break
				}
			}
			return expr, true
		}
	}
	return semantic.ValueExpr{}, false
}

func nullish(f *Facts, lang *gts.Language, n *gts.Node) bool {
	if n == nil {
		return false
	}
	switch n.Type(lang) {
	case "null":
		return true
	case "undefined", "identifier":
		return n.Text(f.Source) == "undefined" && len(f.Lexical.Lookup("undefined", syntax.NodeSpan(n))) == 0
	}
	return false
}

// A parameter property introduces two bindings at the same name token.
// The ordinary parameter stays lexical. Only the field belongs to the class.
func parameterProperties(f *Facts, tree *gts.Tree, signatures []canopy.SignatureFact) {
	lang := tree.Language()
	for _, s := range signatures {
		if s.Name != "constructor" || s.NodeType != "method_definition" {
			continue
		}
		at := Span{Start: int(s.NameStartByte), End: int(s.NameEndByte)}
		i := semantic.EnclosingDeclaration(*f, at)
		if i < 0 || f.Declarations[i].Kind != "method" || f.Declarations[i].NameSpan != at {
			continue
		}
		owner := f.Declarations[i].Parent
		if owner < 0 || f.Declarations[owner].Kind != "class" {
			continue
		}
		for _, param := range s.Parameters {
			node := syntax.NodeAtExactRange(tree.RootNode(), param.StartByte, param.EndByte)
			if node == nil {
				continue
			}
			name := node.ChildByFieldName("pattern", lang)
			if name == nil || name.Type(lang) != "identifier" {
				continue
			}
			for j := 0; j < node.ChildCount(); j++ {
				switch node.Child(j).Type(lang) {
				case "accessibility_modifier", "readonly", "override_modifier":
				default:
					continue
				}
				text := name.Text(f.Source)
				f.Declarations = append(f.Declarations, semantic.Declaration{Kind: "field", Name: text, QualifiedName: f.Declarations[owner].QualifiedName + "." + text, Parent: owner, NameSpan: syntax.NodeSpan(name), Span: syntax.NodeSpan(node)})
				break
			}
		}
	}
}
