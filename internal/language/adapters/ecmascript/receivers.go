package ecmascript

import (
	gts "github.com/odvcencio/gotreesitter"
	canopy "m31labs.dev/canopy/pkg/facts"

	"github.com/compforge/codegraph/internal/frontend/syntax"
	"github.com/compforge/codegraph/internal/ir"
)

// +spec=Arrows inherit the enclosing receiver. Each ordinary function
// owns a new receiver, even if its type is unknown.
// +link=component://docs/analysis.md#接收者绑定
func (r *typeReader) recordReceiver(n *gts.Node) {
	lang, flow := r.lang, r.f.Values
	child := n
	for owner := n.Parent(); owner != nil; child, owner = owner, owner.Parent() {
		switch owner.Type(lang) {
		case "class", "class_declaration", "class_static_block":
			return
		case "method_definition", "public_field_definition":
			// A computed member name executes outside the method body.
			if child.Type(lang) == "computed_property_name" {
				continue
			}
		case "function_expression", "function_declaration", "generator_function", "generator_function_declaration":
		default:
			continue
		}
		at := syntax.NodeSpan(owner)
		if _, ok := flow.Receivers[at]; !ok {
			r.bindReceiver(at, r.implicitReceiver(owner))
		}
		flow.Values[syntax.NodeSpan(n)] = ir.ValueExpr{Op: ir.ReceiverValue, Input: at}
		return
	}
}

func (r *typeReader) bindReceiver(at Span, binding ir.ReceiverBinding) {
	flow := r.f.Values
	if flow.Receivers == nil {
		flow.Receivers = map[Span]ir.ReceiverBinding{}
	}
	flow.Receivers[at] = binding
}

func (r *typeReader) implicitReceiver(owner *gts.Node) ir.ReceiverBinding {
	lang := r.lang
	parent := owner.Parent()
	if parent == nil {
		return ir.ReceiverBinding{}
	}
	switch owner.Type(lang) {
	case "function_expression", "generator_function":
		for parent.Type(lang) == "parenthesized_expression" {
			parent = parent.Parent()
		}
		if parent.Type(lang) == "pair" && parent.Parent().Type(lang) == "object" {
			return ir.ReceiverBinding{Object: syntax.NodeSpan(parent.Parent())}
		}
	case "method_definition", "public_field_definition":
		if parent.Type(lang) == "object" {
			return ir.ReceiverBinding{Object: syntax.NodeSpan(parent)}
		}
		if parent.Type(lang) == "class_body" {
			binding := ir.ReceiverBinding{Class: syntax.NodeSpan(parent.Parent().ChildByFieldName("name", lang))}
			for i := 0; i < owner.ChildCount(); i++ {
				if owner.Child(i).Type(lang) == "static" {
					binding.Static = true
					break
				}
			}
			return binding
		}
	}
	return ir.ReceiverBinding{}
}

func nullish(f *Facts, lang *gts.Language, n *gts.Node) bool {
	if n == nil {
		return false
	}
	return nullishAt(f, n.Type(lang), syntax.NodeSpan(n))
}

func nullishAt(f *Facts, kind string, at Span) bool {
	switch kind {
	case "null":
		return true
	case "undefined", "identifier":
		return string(f.Source[at.Start:at.End]) == "undefined" && len(f.Lexical.Lookup("undefined", at)) == 0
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
		i := ir.EnclosingDeclaration(*f, at)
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
				f.Declarations = append(f.Declarations, ir.Declaration{Kind: "field", Name: text, QualifiedName: f.Declarations[owner].QualifiedName + "." + text, Parent: owner, NameSpan: syntax.NodeSpan(name), Span: syntax.NodeSpan(node)})
				break
			}
		}
	}
}
