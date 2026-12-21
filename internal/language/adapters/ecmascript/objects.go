package ecmascript

import (
	"strings"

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
		name, ok := objectKey(key, r.lang, r.f.Source)
		if !ok {
			obj.Spreads = append(obj.Spreads, Span{})
			continue
		}
		if strings.Contains(name, "\\") {
			obj.IncompleteKeys = true // Escaped identifiers may alias a literal key.
		}
		if name == "__proto__" && item.Type(r.lang) == "pair" {
			obj.IncompleteKeys = true
			continue // A prototype setter does not write an own property.
		}
		field := ir.ObjectField{Declaration: -1, AfterSpreads: len(obj.Spreads)}
		if value != nil {
			switch value.Type(r.lang) {
			case "string", "true", "false", "number":
				if lit, ok := literal(value, r.lang, r.f.Source); ok {
					field.Literal = &lit
				}
			}
		}
		if idx, exists := members[syntax.NodeSpan(key)]; exists {
			field.Declaration = idx
		} else if value != nil {
			field.Span = syntax.NodeSpan(item)
			field.Key = syntax.NodeSpan(key)
			field.Value = operand(value)
		}
		obj.Fields[name] = field
	}
	return obj
}

func objectKey(n *gts.Node, lang *gts.Language, src []byte) (string, bool) {
	if n != nil {
		switch n.Type(lang) {
		case "property_identifier", "shorthand_property_identifier", "shorthand_property_identifier_pattern":
			return n.Text(src), true
		case "string", "number":
			v, ok := literal(n, lang, src)
			return v.Value, ok
		}
	}
	return "", false
}

// +spec=A stored object can narrow a declared union without replacing
// its member declarations. Only the final write after all spreads proves
// a tag. Later writes and joins use the same rules as an equality test.
// +link=component://docs/languages.md#联合类型的条件收窄
func (r flowReader) objectGuards(v ir.FlowVariable, value *gts.Node, out *[]ir.FlowAction) {
	obj := r.unparenthesize(value)
	if obj == nil || obj.Type(r.lang) != "object" {
		return
	}
	bindings := r.file.Lexical.Declared(v.Scope, v.Name, ir.ValueSpace)
	if len(bindings) != 1 {
		return
	}
	flow := r.file.Values
	switch flow.Values[bindings[0].NameSite].Op {
	case ir.NamedType, ir.CompoundType, ir.ComputedType:
	default:
		return
	}
	shape := flow.Literals[syntax.NodeSpan(obj)]
	for i := 0; i < obj.NamedChildCount(); i++ {
		item := obj.NamedChild(i)
		if item.Type(r.lang) != "pair" {
			continue
		}
		name, ok := objectKey(item.ChildByFieldName("key", r.lang), r.lang, r.file.Source)
		field := shape.Fields[name]
		if !ok || field.Span != syntax.NodeSpan(item) || field.AfterSpreads != len(shape.Spreads) {
			continue
		}
		guard := ir.Guard{Variable: v, Predicate: ir.Predicate{Kind: ir.LiteralMatch, Member: name}}
		if r.setTag(&guard, r.unparenthesize(item.ChildByFieldName("value", r.lang))) {
			*out = append(*out, ir.FlowAssume{Test: ir.BranchTest{Guard: guard}})
		}
	}
}
