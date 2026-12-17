package ecmascript

import (
	"github.com/compforge/codegraph/internal/language/syntax"
	"github.com/compforge/codegraph/internal/semantic"
	gts "github.com/odvcencio/gotreesitter"
	canopy "m31labs.dev/canopy/pkg/facts"
)

func isThisParameter(root *gts.Node, lang *gts.Language, p canopy.ParameterFact) bool {
	n := syntax.NodeAtExactRange(root, p.StartByte, p.EndByte)
	if n == nil {
		return false
	}
	pattern := n.ChildByFieldName("pattern", lang)
	return pattern != nil && pattern.Type(lang) == "this"
}

// Function-valued properties have a type annotation rather than a method signature.
func (r *typeReader) recordCallbackSignature(n *gts.Node) {
	f, lang := r.f, r.lang
	ann := r.expressions[syntax.NodeSpan(n.ChildByFieldName("type", lang))]
	if ann == nil || ann.Incomplete || len(ann.Operands) != 1 {
		return
	}
	fn := r.node(ann.Operands[0])
	if fn == nil || fn.Type(lang) != "function_type" || fn.ChildByFieldName("type_parameters", lang) != nil {
		return
	}
	at := syntax.NodeSpan(n.ChildByFieldName("name", lang))
	params := fn.ChildByFieldName("parameters", lang)
	if params == nil {
		return
	}
	for i := 0; i < params.NamedChildCount(); i++ {
		param := params.NamedChild(i)
		if param.Type(lang) == "comment" {
			continue
		}
		pattern := param.ChildByFieldName("pattern", lang)
		if pattern != nil && pattern.Type(lang) == "this" {
			continue
		}
		if pattern == nil || pattern.Type(lang) != "identifier" {
			break
		}
		typ := r.valueType(param.ChildByFieldName("type", lang), false)
		f.Values.Parameters[at] = append(f.Values.Parameters[at], typ)
	}
}

func (r *typeReader) recordCallbacks(obj *gts.Node, args map[Span][]canopy.CallArgumentFact) {
	f, lang := r.f, r.lang
	parent := obj.Parent()
	if parent == nil {
		return
	}
	var hint semantic.CallbackParameter
	switch parent.Type(lang) {
	case "return_statement":
		for owner := parent.Parent(); owner != nil; owner = owner.Parent() {
			switch owner.Type(lang) {
			case "function_declaration", "method_definition", "arrow_function", "function_expression":
				hint.Contract = r.valueType(owner.ChildByFieldName("return_type", lang), true)
				// An async return expression supplies the fulfilled value.
				if len(hint.Contract.Layers) > 0 && hint.Contract.Layers[0] == semantic.PromiseLayer {
					for i := 0; i < owner.ChildCount(); i++ {
						if owner.Child(i).Type(lang) == "async" {
							hint.Contract.Layers = hint.Contract.Layers[1:]
							break
						}
					}
				}
			case "statement_block", "if_statement", "else_clause", "switch_case", "switch_body", "switch_statement":
				continue
			}
			break
		}
	case "variable_declarator":
		hint.Contract = r.valueType(parent.ChildByFieldName("type", lang), true)
	case "arguments":
		call := parent.Parent()
		if call == nil || call.Type(lang) != "call_expression" {
			return
		}
		fn := call.ChildByFieldName("function", lang)
		if fn == nil || fn.Type(lang) != "identifier" {
			return
		}
		for _, arg := range args[syntax.NodeSpan(call)] {
			if arg.Spread {
				return
			}
			if arg.StartByte == obj.StartByte() && arg.EndByte == obj.EndByte() {
				hint.Callee = semantic.ValueExpr{Op: semantic.ValueName, Input: syntax.NodeSpan(fn), Name: fn.Text(f.Source)}
				hint.Argument = arg.Index
				break
			}
		}
	}
	if hint.Contract.Op != semantic.NamedType && hint.Callee.Op == 0 {
		return
	}
	for i := 0; i < obj.NamedChildCount(); i++ {
		member := obj.NamedChild(i)
		var key, fn *gts.Node
		switch member.Type(lang) {
		case "pair":
			key, fn = member.ChildByFieldName("key", lang), member.ChildByFieldName("value", lang)
			if fn == nil || fn.Type(lang) != "arrow_function" {
				continue
			}
		case "method_definition":
			key, fn = member.ChildByFieldName("name", lang), member
			if first := member.Child(0); first != nil && (first.Type(lang) == "get" || first.Type(lang) == "set") {
				continue
			}
		default:
			continue
		}
		if key == nil || key.Type(lang) != "property_identifier" || fn.ChildByFieldName("type_parameters", lang) != nil {
			continue
		}
		hint.Member = key.Text(f.Source)
		forEachUntypedParameter(fn, lang, func(name *gts.Node, index int) {
			hint.Position = index
			f.Values.Callbacks[syntax.NodeSpan(name)] = hint
		})
	}
}
