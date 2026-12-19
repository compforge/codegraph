package ecmascript

import (
	gts "github.com/odvcencio/gotreesitter"

	"github.com/compforge/codegraph/internal/frontend/syntax"
	"github.com/compforge/codegraph/internal/ir"
)

// +spec=A shorthand reads its lexical binding. A pair key never introduces one.
// +link=component://docs/languages.md#对象字面量
func (r *typeReader) objectLiteral(n *gts.Node, members map[Span]int, operand func(*gts.Node) Span) ir.ObjectLiteral {
	obj := ir.ObjectLiteral{Fields: map[string]ir.ObjectField{}}
	for i := 0; i < n.NamedChildCount(); i++ {
		item := n.NamedChild(i)
		var key, value *gts.Node
		switch item.Type(r.lang) {
		case "comment":
			continue
		case "spread_element":
			var at Span
			for j := 0; j < item.NamedChildCount(); j++ {
				if child := item.NamedChild(j); child.Type(r.lang) != "comment" {
					at = operand(child)
				}
			}
			obj.Spreads = append(obj.Spreads, at)
			continue
		case "pair":
			key, value = item.ChildByFieldName("key", r.lang), item.ChildByFieldName("value", r.lang)
		case "shorthand_property_identifier":
			key, value = item, item
		case "method_definition":
			key = item.ChildByFieldName("name", r.lang)
		}
		name, ok := r.objectKey(key)
		if !ok {
			obj.Spreads = append(obj.Spreads, Span{})
			continue
		}
		if name == "__proto__" && item.Type(r.lang) == "pair" {
			continue // A prototype setter does not write an own property.
		}
		field := ir.ObjectField{Declaration: -1, AfterSpreads: len(obj.Spreads)}
		if idx, exists := members[syntax.NodeSpan(key)]; exists {
			field.Declaration = idx
		} else if value != nil {
			field.Key = syntax.NodeSpan(key)
			field.Value = operand(value)
			if value.Type(r.lang) == "string" || value.Type(r.lang) == "template_string" {
				r.f.Values.Values[field.Value] = ir.ValueExpr{Op: ir.IntrinsicValue, Intrinsic: ir.String}
			}
		}
		obj.Fields[name] = field
	}
	return obj
}

func (r *typeReader) objectKey(n *gts.Node) (string, bool) {
	if n != nil {
		switch n.Type(r.lang) {
		case "property_identifier", "shorthand_property_identifier", "shorthand_property_identifier_pattern":
			return n.Text(r.f.Source), true
		case "string", "number":
			v, ok := literal(n, r.lang, r.f.Source)
			return v.Value, ok
		}
	}
	return "", false
}
