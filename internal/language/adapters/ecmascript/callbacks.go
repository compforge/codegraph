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
func (r *typeReader) recordArguments(site Span, args []canopy.CallArgumentFact) {
	flow := r.f.Values
	var operands []Span
	expr := flow.Values[site]
	explicit := len(flow.TypeArguments[site]) != 0
	if len(args) > 0 && !args[0].Spread && (!explicit || expr.Op == ir.MethodResult) {
		operands = make([]Span, 0, len(args))
	}
	for _, arg := range args {
		if arg.Spread {
			expr.Spread = true
			flow.Values[site] = expr
			break
		}
		at := Span{Start: int(arg.StartByte), End: int(arg.EndByte)}
		if operands != nil {
			if len(operands) != arg.Index {
				break
			}
			operands = append(operands, at)
			if arg.NodeType == "identifier" {
				flow.Values[at] = ir.ValueExpr{Op: ir.ValueName, Name: string(r.f.Source[at.Start:at.End])}
				if !explicit {
					flow.CallbackNames = append(flow.CallbackNames, at)
				}
			}
		}
		if acceptsContext(arg.NodeType) {
			flow.Contexts[at] = ir.TypeContext{Kind: ir.ArgumentContext, Parent: site, Slot: arg.Index}
		}
	}
	if len(operands) != 0 {
		flow.Arguments[site] = operands
	}
}

func acceptsContext(kind string) bool {
	switch kind {
	case "object", "array", "arrow_function", "function_expression", "method_definition", "call_expression", "parenthesized_expression", "ternary_expression", "non_null_expression":
		return true
	}
	return false
}

// +spec=Record one edge at a time in the pre-order walk. A parameter can
// consume an expected type without assigning it to the expression's value.
// +link=component://docs/analysis.md#上下文类型
func (r *typeReader) recordExpressionContext(n *gts.Node) {
	lang, flow := r.lang, r.f.Values
	kind := n.Type(lang)
	if !acceptsContext(kind) {
		return
	}
	at := syntax.NodeSpan(n)
	parent := n.Parent()
	if parent == nil {
		return
	}
	switch parent.Type(lang) {
	case "variable_declarator", "public_field_definition":
		if typ := parent.ChildByFieldName("type", lang); typ != nil {
			ann := r.valueType(typ)
			flow.Contexts[at] = ir.TypeContext{Kind: ir.AnnotationContext, Annotation: &ann}
		}
	case "return_statement", "arrow_function":
		r.returnContext(n)
	case "arguments":
		if ann := n.ChildByFieldName("return_type", lang); ann != nil && !n.HasError() && n.ChildByFieldName("type_parameters", lang) == nil {
			flow.Results[at] = r.valueType(ann)
		}
	}
	if flow.Contexts[at].Kind == 0 {
		return
	}
	link := func(child *gts.Node, edge ir.TypeContext) {
		if child != nil && acceptsContext(child.Type(lang)) {
			edge.Parent = at
			flow.Contexts[syntax.NodeSpan(child)] = edge
		}
	}
	switch kind {
	case "parenthesized_expression", "non_null_expression":
		if n.NamedChildCount() == 1 {
			link(n.NamedChild(0), ir.TypeContext{Kind: ir.TransparentContext})
		}
	case "ternary_expression":
		for _, name := range []string{"consequence", "alternative"} {
			link(n.ChildByFieldName(name, lang), ir.TypeContext{Kind: ir.TransparentContext})
		}
	case "array":
		slot := 0
		for i := 0; i < n.ChildCount(); i++ {
			child := n.Child(i)
			switch child.Type(lang) {
			case "spread_element":
				return
			case ",":
				slot++
			default:
				link(child, ir.TypeContext{Kind: ir.ElementContext, Slot: slot})
			}
		}
	case "object":
		for i := 0; i < n.NamedChildCount(); i++ {
			m := n.NamedChild(i)
			var key, value *gts.Node
			switch m.Type(lang) {
			case "pair":
				key, value = m.ChildByFieldName("key", lang), m.ChildByFieldName("value", lang)
			case "method_definition":
				if first := m.Child(0); first != nil && (first.Type(lang) == "get" || first.Type(lang) == "set") {
					continue
				}
				key, value = m.ChildByFieldName("name", lang), m
			default:
				continue
			}
			if name, ok := r.objectKey(key); ok && name != "__proto__" {
				link(value, ir.TypeContext{Kind: ir.MemberContext, Member: name})
			}
		}
	case "arrow_function", "function_expression", "method_definition":
		if n.ChildByFieldName("type_parameters", lang) != nil {
			return
		}
		forEachUntypedParameter(n, lang, func(name *gts.Node, index int) {
			if name.Type(lang) != "rest_pattern" {
				flow.Contexts[syntax.NodeSpan(name)] = ir.TypeContext{Kind: ir.ParameterContext, Parent: at, Slot: index}
			}
		})
	}
}

func (r *typeReader) returnContext(value *gts.Node) {
	lang, flow, at := r.lang, r.f.Values, syntax.NodeSpan(value)
	for owner := value.Parent(); owner != nil; owner = owner.Parent() {
		switch owner.Type(lang) {
		case "function_declaration", "method_definition", "arrow_function", "function_expression":
			typ := owner.ChildByFieldName("return_type", lang)
			async := false
			for i := 0; i < owner.ChildCount(); i++ {
				if owner.Child(i).Type(lang) == "async" {
					async = true
					break
				}
			}
			if typ != nil {
				ann := r.valueType(typ)
				if async && len(ann.Layers) > 0 && ann.Layers[0] == ir.PromiseLayer {
					ann.Layers = ann.Layers[1:]
				}
				flow.Contexts[at] = ir.TypeContext{Kind: ir.AnnotationContext, Annotation: &ann}
			} else if !async && flow.Contexts[syntax.NodeSpan(owner)].Kind != 0 {
				flow.Contexts[at] = ir.TypeContext{Kind: ir.ReturnContext, Parent: syntax.NodeSpan(owner)}
			}
			return
		}
	}
}

// Keep the tested slot in declaration order. A this parameter has no
// runtime position and an assertion signature has no positive test result.
func (r *typeReader) recordPredicate(annotation *gts.Node) {
	lang, fn := r.lang, annotation.Parent()
	if annotation.HasError() || annotation.NamedChildCount() != 1 || fn == nil || fn.ChildByFieldName("type_parameters", lang) != nil {
		return
	}
	predicate := annotation.NamedChild(0)
	name := predicate.ChildByFieldName("name", lang)
	params := fn.ChildByFieldName("parameters", lang)
	if name == nil || name.Type(lang) != "identifier" || params == nil {
		return
	}
	var at Span
	switch fn.Type(lang) {
	case "function_declaration":
		at = syntax.NodeSpan(fn.ChildByFieldName("name", lang))
	case "function_expression", "arrow_function":
		at = syntax.NodeSpan(fn)
		if parent := fn.Parent(); parent != nil && parent.Type(lang) == "variable_declarator" {
			at = syntax.NodeSpan(parent.ChildByFieldName("name", lang))
		}
	default:
		return
	}
	for i, slot := 0, 0; i < params.NamedChildCount(); i++ {
		param := params.NamedChild(i)
		pattern := param.ChildByFieldName("pattern", lang)
		if param.Type(lang) == "comment" || pattern != nil && pattern.Type(lang) == "this" {
			continue
		}
		if pattern != nil && pattern.Type(lang) == "identifier" && pattern.Text(r.f.Source) == name.Text(r.f.Source) {
			if r.f.Values.Predicates == nil {
				r.f.Values.Predicates = map[Span]ir.TypePredicate{}
			}
			r.f.Values.Predicates[at] = ir.TypePredicate{Parameter: slot, Type: r.valueType(predicate.ChildByFieldName("type", lang))}
			return
		}
		slot++
	}
}
