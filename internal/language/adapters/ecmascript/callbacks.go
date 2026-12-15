package ecmascript

import (
	"github.com/compforge/codegraph/internal/analysis"
	"github.com/compforge/codegraph/internal/language/syntax"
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

// +spec=A callback contract can be named by a non-generic alias. Keep its arguments at the definition, even if a consumer imports the alias under another name.
// +link=component://docs/languages.md
func application(f *Facts, lang *gts.Language, n *gts.Node) analysis.ValueExpr {
	return valueType(f, lang, n, f.Values.TypeArguments)
}

func typeArguments(f *Facts, lang *gts.Language, args *gts.Node) []analysis.ValueExpr {
	var values []analysis.ValueExpr
	for i := 0; i < args.NamedChildCount(); i++ {
		arg := args.NamedChild(i)
		if arg.Type(lang) != "comment" {
			values = append(values, namedValueType(f, lang, arg))
		}
	}
	return values
}

// Function-valued properties have a type annotation rather than a method signature.
func recordCallbackSignature(f *Facts, lang *gts.Language, n *gts.Node) {
	ann := n.ChildByFieldName("type", lang)
	if ann == nil {
		return
	}
	fn := ann.NamedChild(0)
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
		typ := namedValueType(f, lang, param.ChildByFieldName("type", lang))
		f.Values.Parameters[at] = append(f.Values.Parameters[at], typ)
	}
}

func recordCallbacks(f *Facts, lang *gts.Language, obj *gts.Node, args map[Span][]canopy.CallArgumentFact) {
	parent := obj.Parent()
	if parent == nil {
		return
	}
	var hint analysis.CallbackParameter
	switch parent.Type(lang) {
	case "return_statement":
		for owner := parent.Parent(); owner != nil; owner = owner.Parent() {
			switch owner.Type(lang) {
			case "function_declaration", "method_definition", "arrow_function", "function_expression":
				hint.Contract = application(f, lang, owner.ChildByFieldName("return_type", lang))
			case "statement_block", "if_statement", "else_clause", "switch_case", "switch_body", "switch_statement":
				continue
			}
			break
		}
	case "variable_declarator":
		hint.Contract = application(f, lang, parent.ChildByFieldName("type", lang))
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
				hint.Callee = analysis.ValueExpr{Op: analysis.ValueName, Input: syntax.NodeSpan(fn), Name: fn.Text(f.Source)}
				hint.Argument = arg.Index
				break
			}
		}
	}
	if hint.Contract.Op != analysis.NamedType && hint.Callee.Op == 0 {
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
