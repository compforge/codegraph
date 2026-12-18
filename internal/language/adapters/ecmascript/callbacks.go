package ecmascript

import (
	gts "github.com/odvcencio/gotreesitter"
	canopy "m31labs.dev/canopy/pkg/facts"

	"github.com/compforge/codegraph/internal/frontend/syntax"
	"github.com/compforge/codegraph/internal/ir"
)

// A literal's name (if any) is private to its own body.
type functionLiteral string

func (l functionLiteral) Language() string { return string(l) }

// +spec=Named initializers and direct callback arguments already have owners.
// Other function values own their deferred bodies at a distinct source token.
// +link=component://docs/languages.md#javascript--typescript--tsx
func (d *Dialect) functionLiterals(f *Facts, tree *gts.Tree, arguments []canopy.CallArgumentFact) {
	lang := tree.Language()
	owned := map[Span]bool{}
	for _, arg := range arguments {
		if arg.Kind == "func_literal" && !arg.Spread {
			owned[Span{Start: int(arg.StartByte), End: int(arg.EndByte)}] = true
		}
	}
	for _, decl := range f.Declarations {
		if decl.Callable {
			if n := syntax.NodeAtExactRange(tree.RootNode(), uint32(decl.Start), uint32(decl.End)); n != nil {
				owned[syntax.NodeSpan(n.ChildByFieldName("value", lang))] = true
			}
		}
	}
	before := len(f.Declarations)
	syntax.Walk(tree.RootNode(), func(n *gts.Node) {
		switch n.Type(lang) {
		case "arrow_function", "function_expression", "generator_function":
		default:
			return
		}
		span := syntax.NodeSpan(n)
		if owned[span] {
			return
		}
		name := n.ChildByFieldName("name", lang)
		if name == nil {
			for i := 0; i < n.ChildCount(); i++ {
				token := n.Child(i)
				if token.Type(lang) == "=>" || token.Type(lang) == "function" {
					name = token
					break
				}
			}
		}
		if name == nil || name.IsMissing() {
			d.unowned = append(d.unowned, span)
			return
		}
		f.Declarations = append(f.Declarations, ir.Declaration{
			Kind: "function", Name: name.Text(f.Source), NameSpan: syntax.NodeSpan(name), Span: span, Extension: functionLiteral(f.Language),
		})
	})
	if len(f.Declarations) != before {
		syntax.AssignDeclarationParents(f.Declarations, f.Language)
	}
}

func isThisParameter(root *gts.Node, lang *gts.Language, p canopy.ParameterFact) bool {
	n := syntax.NodeAtExactRange(root, p.StartByte, p.EndByte)
	if n == nil {
		return false
	}
	pattern := n.ChildByFieldName("pattern", lang)
	return pattern != nil && pattern.Type(lang) == "this"
}

// Function types have no declaration name. Their own span identifies the
// signature even when a type alias carries it into another document.
func (r *typeReader) recordFunctionType(fn *gts.Node) {
	f, lang := r.f, r.lang
	if fn.HasError() || fn.ChildByFieldName("type_parameters", lang) != nil {
		return
	}
	at := syntax.NodeSpan(fn)
	// A function type supplies a lazy parameter tuple and a separate result.
	f.Values.Results[at] = r.valueType(fn.ChildByFieldName("return_type", lang))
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
		typ := r.valueType(param.ChildByFieldName("type", lang))
		f.Values.TypeArguments[at] = append(f.Values.TypeArguments[at], typ)
	}
}

// +spec=An argument after a spread has no proven positional slot.
// +link=component://docs/analysis.md#上下文类型
func (r *typeReader) recordArguments(call *gts.Node, site Span, args []canopy.CallArgumentFact) {
	flow := r.f.Values
	var operands []Span
	op := flow.Values[site].ArrayResult
	mapping := op == ir.MapArray || op == ir.FlatMapArray
	explicit := len(flow.TypeArguments[site]) != 0
	if len(args) > 0 && !args[0].Spread && (!explicit || mapping) {
		operands = make([]Span, 0, len(args))
	}
	for _, arg := range args {
		if arg.Spread {
			break
		}
		if operands != nil {
			if len(operands) != arg.Index {
				break
			}
			at := Span{Start: int(arg.StartByte), End: int(arg.EndByte)}
			operands = append(operands, at)
			if arg.NodeType == "identifier" {
				flow.Values[at] = ir.ValueExpr{Op: ir.ValueName, Name: string(r.f.Source[at.Start:at.End])}
				if mapping && arg.Index == 0 && !explicit {
					flow.CallbackNames = append(flow.CallbackNames, at)
				}
			}
		}
		switch arg.NodeType {
		case "object", "arrow_function", "function_expression":
			if value := syntax.NodeAtExactRange(call, arg.StartByte, arg.EndByte); value != nil {
				r.recordContext(value, ir.TypeContext{Call: site, Slot: arg.Index})
			}
		}
	}
	if len(operands) != 0 {
		flow.Arguments[site] = operands
	}
}

func (r *typeReader) recordAnnotatedContext(value *gts.Node) {
	lang, parent := r.lang, value.Parent()
	if parent == nil {
		return
	}
	var source ir.TypeContext
	switch parent.Type(lang) {
	case "arguments":
		// Inline callbacks use the same site for annotations and body summaries.
		if ann := value.ChildByFieldName("return_type", lang); ann != nil && !value.HasError() && value.ChildByFieldName("type_parameters", lang) == nil {
			r.f.Values.Results[syntax.NodeSpan(value)] = r.valueType(ann)
		}
		return
	case "return_statement":
		for owner := parent.Parent(); owner != nil; owner = owner.Parent() {
			switch owner.Type(lang) {
			case "function_declaration", "method_definition", "arrow_function", "function_expression":
				source.Annotation = r.valueType(owner.ChildByFieldName("return_type", lang))
				// An async return expression supplies the fulfilled value.
				if len(source.Annotation.Layers) > 0 && source.Annotation.Layers[0] == ir.PromiseLayer {
					for i := 0; i < owner.ChildCount(); i++ {
						if owner.Child(i).Type(lang) == "async" {
							source.Annotation.Layers = source.Annotation.Layers[1:]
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
		source.Annotation = r.valueType(parent.ChildByFieldName("type", lang))
	}
	if source.Annotation.Op != 0 {
		r.recordContext(value, source)
	}
}

func (r *typeReader) recordContext(value *gts.Node, source ir.TypeContext) {
	f, lang := r.f, r.lang
	call := f.Values.Values[source.Call]
	bind := func(fn *gts.Node, member string) {
		if fn.ChildByFieldName("type_parameters", lang) != nil {
			return
		}
		forEachUntypedParameter(fn, lang, func(name *gts.Node, index int) {
			if name.Type(lang) == "rest_pattern" {
				return
			}
			param := ir.ParameterContext{Source: &source, Member: member, Position: index}
			if member == "" && call.Op == ir.MethodResult && source.Slot == 0 {
				param.ArrayRole = arrayParameter(call.Name, index)
			}
			f.Values.Contexts[syntax.NodeSpan(name)] = param
		})
	}
	if value.Type(lang) != "object" {
		bind(value, "")
		return
	}
	for i := 0; i < value.NamedChildCount(); i++ {
		member := value.NamedChild(i)
		var key, fn *gts.Node
		switch member.Type(lang) {
		case "pair":
			key, fn = member.ChildByFieldName("key", lang), member.ChildByFieldName("value", lang)
			if fn == nil || fn.Type(lang) != "arrow_function" && fn.Type(lang) != "function_expression" {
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
		if key != nil && key.Type(lang) == "property_identifier" {
			bind(fn, key.Text(f.Source))
		}
	}
}

// The resolver must still prove an array receiver. User-defined methods
// with these names get their parameter types from the selected declaration.
func arrayParameter(method string, index int) ir.ArrayParameterRole {
	switch method {
	case "map", "flatMap", "filter", "find", "findLast", "findIndex", "findLastIndex", "every", "some", "forEach":
		switch index {
		case 0:
			return ir.ElementParameter
		case 1:
			return ir.IndexParameter
		}
	case "sort", "toSorted":
		if index < 2 {
			return ir.ElementParameter
		}
	case "reduce", "reduceRight":
		switch index {
		case 1:
			return ir.ElementParameter
		case 2:
			return ir.IndexParameter
		}
	}
	return 0
}
