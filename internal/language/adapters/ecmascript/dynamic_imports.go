package ecmascript

import (
	gts "github.com/odvcencio/gotreesitter"

	"github.com/compforge/codegraph/internal/frontend/syntax"
	"github.com/compforge/codegraph/internal/ir"
)

// +spec=An awaited literal import supplies a namespace. Only a statically selected key reads an export; the destructured local keeps its lexical identity.
// +link=component://docs/languages.md
func (d *Dialect) bindDynamicImports(f *Facts, lang *gts.Language) {
	l := f.Lexical
	if len(d.constants) == 0 {
		return
	}
	namespaces := make(map[Span]int)
	bind := func(pattern *gts.Node, i int) {
		switch pattern.Type(lang) {
		case "identifier":
			namespaces[syntax.NodeSpan(pattern)] = i
		case "object_pattern":
			imp := &f.Imports[i]
			for j := 0; j < pattern.NamedChildCount(); j++ {
				key, value := patternProperty(pattern.NamedChild(j), lang)
				if key == nil || (value.Type(lang) != "identifier" && value.Type(lang) != "shorthand_property_identifier_pattern") {
					continue
				}
				at := syntax.NodeSpan(key)
				l.AddInlineImport(at, i, len(imp.Bindings))
				imp.Bindings = append(imp.Bindings, ir.ImportBinding{Name: key.Text(f.Source), NameSpan: at, Span: at})
			}
		}
	}
	for _, decl := range d.constants {
		pattern, value := decl.ChildByFieldName("name", lang), decl.ChildByFieldName("value", lang)
		if pattern == nil || value == nil {
			continue
		}
		if value.Type(lang) == "identifier" {
			visible := l.Lookup(value.Text(f.Source), syntax.NodeSpan(value))
			if len(visible) == 1 {
				if i, ok := namespaces[visible[0].NameSite]; ok {
					bind(pattern, i)
				}
			}
			continue
		}
		if value.Type(lang) != "await_expression" || value.NamedChildCount() != 1 {
			continue
		}
		call := value.NamedChild(0)
		if i, ok := d.dynamicImports[syntax.NodeSpan(call)]; ok {
			bind(pattern, i)
			continue
		}
		if pattern.Type(lang) != "array_pattern" || call.Type(lang) != "call_expression" {
			continue
		}
		items := promiseAllItems(f, l, call, lang)
		if len(items) == 0 {
			continue
		}
		for k, dest := range arrayPositions(pattern, lang) {
			if k >= len(items) {
				break
			}
			if i, ok := d.dynamicImports[syntax.NodeSpan(items[k])]; ok && dest != nil {
				bind(dest, i)
			}
		}
	}
}

func promiseAllItems(f *Facts, l *ir.SymbolTable, call *gts.Node, lang *gts.Language) []*gts.Node {
	fn, args := call.ChildByFieldName("function", lang), call.ChildByFieldName("arguments", lang)
	if fn == nil || fn.Type(lang) != "member_expression" || args == nil || args.NamedChildCount() != 1 {
		return nil
	}
	obj, method := fn.ChildByFieldName("object", lang), fn.ChildByFieldName("property", lang)
	if obj == nil || obj.Text(f.Source) != "Promise" || method == nil || method.Text(f.Source) != "all" {
		return nil
	}
	array := args.NamedChild(0)
	if array.Type(lang) != "array" || len(l.LookupIn("Promise", syntax.NodeSpan(obj), ir.ValueSpace)) != 0 {
		return nil
	}
	return arrayPositions(array, lang)
}

// A hole consumes a position. A spread makes all following positions unknown.
func arrayPositions(n *gts.Node, lang *gts.Language) []*gts.Node {
	var items []*gts.Node
	var item *gts.Node
	for i := 0; i < n.ChildCount(); i++ {
		child := n.Child(i)
		switch child.Type(lang) {
		case "comment", "[", "]":
		case "spread_element":
			return items
		case "rest_pattern":
			return append(items, child)
		case ",":
			items = append(items, item)
			item = nil
		default:
			item = child
		}
	}
	if item != nil {
		items = append(items, item)
	}
	return items
}
