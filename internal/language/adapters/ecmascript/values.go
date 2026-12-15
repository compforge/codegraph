package ecmascript

import (
	"github.com/compforge/codegraph/internal/analysis"
	"github.com/compforge/codegraph/internal/language/syntax"
	gts "github.com/odvcencio/gotreesitter"
	canopy "m31labs.dev/canopy/pkg/facts"
)

// +spec=Value flow uses the written annotation site, never the scope of a subsequent selector.
// +link=component://docs/languages.md
func extractValues(f *Facts, tree *gts.Tree, facts canopy.FactSet) {
	if f.Language == "javascript" {
		return
	}
	lang, root := tree.Language(), tree.RootNode()
	flow := &analysis.ValueFlow{
		Values: map[Span]analysis.ValueExpr{}, Results: map[Span]analysis.ValueExpr{}, Receivers: map[Span]Span{},
		Callbacks: map[Span]analysis.CallbackParameter{}, Parameters: map[Span][]analysis.ValueExpr{},
		TypeParameters: map[Span][]string{}, TypeArguments: map[Span][]analysis.ValueExpr{},
		Objects: map[Span]map[string][]int{}, Static: map[Span]bool{},
	}
	f.Values = flow
	members := map[Span]int{}
	for i, d := range f.Declarations {
		if d.Kind == "property" || d.Kind == "method" {
			members[d.NameSpan] = i
		}
	}
	annotation := func(start, end uint32) analysis.ValueExpr {
		return namedValueType(f, lang, syntax.NodeAtExactRange(root, start, end))
	}
	for _, d := range facts.Declarations {
		if d.Type != "" {
			at := Span{Start: int(d.NameStartByte), End: int(d.NameEndByte)}
			flow.Values[at] = annotation(d.TypeStartByte, d.TypeEndByte)
		}
	}
	for _, s := range facts.Signatures {
		signature := Span{Start: int(s.NameStartByte), End: int(s.NameEndByte)}
		// A generic method may shadow its interface's type parameters.
		contextual := s.NodeType == "method_signature" && len(s.TypeParameters) == 0 || s.Kind == "function"
		for _, p := range s.Parameters {
			// TypeScript's explicit this parameter has no argument position.
			if p.Name == "this" || p.Name == "" && p.Type != "" && isThisParameter(root, lang, p) {
				continue
			}
			if contextual {
				var param analysis.ValueExpr
				if p.Type != "" && !p.Variadic {
					param = application(f, lang, syntax.NodeAtExactRange(root, p.TypeStartByte, p.TypeEndByte))
				}
				flow.Parameters[signature] = append(flow.Parameters[signature], param)
			}
			if p.Type == "" || p.Variadic {
				continue
			}
			at := Span{Start: int(p.NameStartByte), End: int(p.NameEndByte)}
			if p.Name == "" {
				param := syntax.NodeAtExactRange(root, p.StartByte, p.EndByte)
				if param == nil {
					continue
				}
				at = syntax.NodeSpan(param.ChildByFieldName("pattern", lang))
				if at.End == 0 {
					continue
				}
			}
			flow.Values[at] = annotation(p.TypeStartByte, p.TypeEndByte)
		}
		for _, modifier := range s.Modifiers {
			if modifier.NodeType == "static" {
				flow.Static[signature] = true
			}
		}
		if len(s.Results) == 1 && s.Name != "" {
			r := s.Results[0]
			flow.Results[signature] = annotation(r.TypeStartByte, r.TypeEndByte)
		}
	}
	operand := func(n *gts.Node) Span {
		span := syntax.NodeSpan(n)
		if n != nil && n.Type(lang) == "identifier" {
			flow.Values[span] = analysis.ValueExpr{Op: analysis.ValueName, Name: n.Text(f.Source)}
		}
		return span
	}
	// Canopy records the complete new expression and the constructor name separately.
	for _, call := range facts.Calls {
		if call.Kind == "constructor" && call.Name != "" {
			site := Span{Start: int(call.StartByte), End: int(call.EndByte)}
			flow.Values[site] = analysis.ValueExpr{
				Op: analysis.ConstructedType, Name: call.Name, Qualifier: call.Receiver,
				Input: Span{Start: int(call.NameStartByte), End: int(call.NameEndByte)},
			}
		}
	}
	arguments := syntax.ArgumentsByCall(facts.CallArguments)
	syntax.Walk(root, func(n *gts.Node) {
		span := syntax.NodeSpan(n)
		field := func(key string) *gts.Node { return n.ChildByFieldName(key, lang) }
		switch n.Type(lang) {
		case "interface_declaration":
			if params := field("type_parameters"); params != nil {
				at := syntax.NodeSpan(field("name"))
				for i := 0; i < params.NamedChildCount(); i++ {
					if name := params.NamedChild(i).ChildByFieldName("name", lang); name != nil {
						flow.TypeParameters[at] = append(flow.TypeParameters[at], name.Text(f.Source))
					}
				}
			}
		case "property_signature":
			recordCallbackSignature(f, lang, n)
		case "object":
			recordCallbacks(f, lang, n, arguments)
		case "type_alias_declaration":
			if field("type_parameters") == nil {
				flow.Values[syntax.NodeSpan(field("name"))] = application(f, lang, field("value"))
			}
		case "object_type":
			// Neighbouring parameters and nested types can declare the same name.
			for i := 0; i < n.NamedChildCount(); i++ {
				m := n.NamedChild(i)
				if m.Type(lang) != "property_signature" && m.Type(lang) != "method_signature" {
					continue
				}
				if idx, ok := members[syntax.NodeSpan(m.ChildByFieldName("name", lang))]; ok {
					if flow.Objects[span] == nil {
						flow.Objects[span] = map[string][]int{}
					}
					name := f.Declarations[idx].Name
					flow.Objects[span][name] = append(flow.Objects[span][name], idx)
				}
			}
		case "for_in_statement":
			k, op, left, right := field("kind"), field("operator"), field("left"), field("right")
			if k != nil && k.Text(f.Source) == "const" && op != nil && op.Text(f.Source) == "of" && left != nil && right != nil {
				for i := 0; i < n.ChildCount() && n.Child(i).StartByte() < k.StartByte(); i++ {
					if n.Child(i).Type(lang) == "await" {
						return
					}
				}
				flow.Values[syntax.NodeSpan(left)] = analysis.ValueExpr{Op: analysis.ContextualElement, Input: operand(right)}
			}
		case "object_pattern", "array_pattern":
			if _, ok := flow.Values[span]; ok {
				bindPattern(f, lang, n)
			}
		case "public_field_definition":
			at := syntax.NodeSpan(field("name"))
			readonly := false
			for i := 0; i < n.ChildCount(); i++ {
				switch n.Child(i).Type(lang) {
				case "static":
					flow.Static[at] = true
				case "readonly":
					readonly = true
				}
			}
			if readonly && !flow.Static[at] && field("type") == nil {
				if seed := flow.Values[syntax.InitializerSite(field("value"), lang)]; seed.Op == analysis.ConstructedType {
					flow.Values[at] = seed
				}
			}
		case "lexical_declaration":
			if k := field("kind"); k == nil || k.Text(f.Source) != "const" {
				return
			}
			for i := 0; i < n.NamedChildCount(); i++ {
				d := n.NamedChild(i)
				name, value := d.ChildByFieldName("name", lang), d.ChildByFieldName("value", lang)
				if name == nil || value == nil {
					continue
				}
				at := syntax.NodeSpan(name)
				// A written annotation, even an unsupported one, takes precedence.
				if _, typed := flow.Values[at]; typed {
					continue
				}
				if ann := d.ChildByFieldName("type", lang); ann != nil {
					flow.Values[at] = namedValueType(f, lang, ann)
				} else {
					flow.Values[at] = analysis.ValueExpr{Op: analysis.AliasValue, Input: operand(value)}
				}
			}
		case "parenthesized_expression", "non_null_expression":
			if n.NamedChildCount() == 1 {
				flow.Values[span] = analysis.ValueExpr{Op: analysis.AliasValue, Input: operand(n.NamedChild(0))}
			}
		case "await_expression":
			if n.NamedChildCount() == 1 {
				flow.Values[span] = analysis.ValueExpr{Op: analysis.AwaitValue, Input: operand(n.NamedChild(0))}
			}
		case "call_expression":
			fn := field("function")
			if fn == nil {
				return
			}
			switch fn.Type(lang) {
			case "identifier":
				flow.Values[span] = analysis.ValueExpr{Op: analysis.CallResult, Name: fn.Text(f.Source), Input: syntax.NodeSpan(fn)}
			case "member_expression":
				object, prop := fn.ChildByFieldName("object", lang), fn.ChildByFieldName("property", lang)
				if object == nil || prop == nil || prop.Type(lang) != "property_identifier" {
					return
				}
				name, recv := prop.Text(f.Source), operand(object)
				flow.Values[span] = analysis.ValueExpr{Op: analysis.MethodResult, Input: recv, Name: name, ArrayResult: arrayResult(name)}
				for _, arg := range arguments[span] {
					if arg.Index == 0 && arg.Kind == "func_literal" && !arg.Spread {
						callback := syntax.NodeAtExactRange(n, arg.StartByte, arg.EndByte)
						bindArrayCallback(flow, lang, callback, name, recv)
					}
				}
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

func patternProperty(n *gts.Node, lang *gts.Language) (key, value *gts.Node) {
	switch n.Type(lang) {
	case "shorthand_property_identifier_pattern":
		return n, n
	case "pair_pattern":
		key, value = n.ChildByFieldName("key", lang), n.ChildByFieldName("value", lang)
		if key != nil && key.Type(lang) == "property_identifier" && value != nil {
			return key, value
		}
	}
	return nil, nil
}

// +spec=Only a static key or array element projects a type into a nested binding. Defaults, computed keys and rest bindings need separate proofs.
func bindPattern(f *Facts, lang *gts.Language, n *gts.Node) {
	input := syntax.NodeSpan(n)
	for i := 0; i < n.NamedChildCount(); i++ {
		child := n.NamedChild(i)
		value := child
		expr := analysis.ValueExpr{Op: analysis.ElementValue, Input: input}
		if n.Type(lang) == "object_pattern" {
			var key *gts.Node
			key, value = patternProperty(child, lang)
			if key == nil {
				continue
			}
			f.Values.Receivers[syntax.NodeSpan(key)] = input
			expr.Op, expr.Name = analysis.MemberValue, key.Text(f.Source)
		}
		switch value.Type(lang) {
		case "identifier", "shorthand_property_identifier_pattern", "array_pattern", "object_pattern":
			f.Values.Values[syntax.NodeSpan(value)] = expr
		}
	}
}

// +spec=Count all non-nullish alternatives before binding. An unknown type cannot be discarded to make another target unique.
// +link=component://docs/languages.md
func nullableMemberType(union *gts.Node, lang *gts.Language) *gts.Node {
	var member *gts.Node
	nullish := false
	gts.Walk(union, func(n *gts.Node, _ int) gts.WalkAction {
		if !n.IsNamed() {
			return gts.WalkSkipChildren
		}
		switch n.Type(lang) {
		case "union_type", "parenthesized_type":
			return gts.WalkContinue
		case "comment":
			return gts.WalkSkipChildren
		case "literal_type":
			if n.NamedChildCount() == 1 {
				switch n.NamedChild(0).Type(lang) {
				case "null", "undefined":
					nullish = true
					return gts.WalkSkipChildren
				}
			}
		}
		if member != nil {
			member = nil
			return gts.WalkStop
		}
		member = n
		return gts.WalkSkipChildren
	})
	if !nullish {
		return nil
	}
	return member
}

func namedValueType(f *Facts, lang *gts.Language, n *gts.Node) analysis.ValueExpr {
	return valueType(f, lang, n, nil)
}

// Only callback contracts need the outer type arguments. Argument types themselves
// use ordinary member lookup without recursively expanding nested generics.
func valueType(f *Facts, lang *gts.Language, n *gts.Node, arguments map[Span][]analysis.ValueExpr) analysis.ValueExpr {
	var v analysis.ValueExpr
	for n != nil {
		switch n.Type(lang) {
		case "union_type":
			n = nullableMemberType(n, lang)
			v.Nullable = true
			continue
		case "readonly_type", "parenthesized_type", "type_annotation":
		case "array_type":
			v.Layers = append(v.Layers, analysis.ArrayLayer)
		case "generic_type":
			name, args := n.ChildByFieldName("name", lang), n.ChildByFieldName("type_arguments", lang)
			if name == nil || args == nil {
				return analysis.ValueExpr{}
			}
			text, at := name.Text(f.Source), syntax.NodeSpan(name)
			var layer analysis.TypeLayer
			switch text {
			case "Array", "ReadonlyArray":
				layer = analysis.ArrayLayer
			case "Promise", "PromiseLike":
				layer = analysis.PromiseLayer
			default:
				// +spec=Member lookup only needs the declared class or interface. Do not infer a member's type from the receiver's arguments.
				// +link=component://docs/languages.md
				if arguments != nil && len(v.Layers) == 0 {
					arguments[at] = typeArguments(f, lang, args)
				}
				v.Generic = true
				n = name
				continue
			}
			if f.Lexical.TypeParameterAt(text, at) || len(f.Lexical.Lookup(text, at)) > 0 {
				return analysis.ValueExpr{}
			}
			v.Layers = append(v.Layers, layer)
			n = args
		case "object_type":
			v.Op, v.Input = analysis.ObjectType, syntax.NodeSpan(n)
			return v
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
			return analysis.ValueExpr{}
		}
		if n.NamedChildCount() != 1 {
			break
		}
		n = n.NamedChild(0)
	}
	return analysis.ValueExpr{}
}

// These operations only apply to a receiver proven to be an array during binding.
func arrayResult(name string) analysis.ValueOp {
	switch name {
	case "filter", "slice", "sort", "toSorted", "reverse", "toReversed":
		return analysis.AliasValue
	case "find", "findLast", "at", "pop", "shift":
		return analysis.ElementValue
	}
	return 0
}

func bindArrayCallback(flow *analysis.ValueFlow, lang *gts.Language, fn *gts.Node, method string, recv Span) {
	if fn == nil {
		return
	}
	first, last := 0, 0
	switch method {
	case "map", "flatMap", "filter", "find", "findLast", "findIndex", "findLastIndex", "every", "some", "forEach":
	case "sort", "toSorted":
		last = 1
	case "reduce", "reduceRight":
		first, last = 1, 1
	default:
		return
	}
	forEachUntypedParameter(fn, lang, func(name *gts.Node, index int) {
		if index < first || index > last {
			return
		}
		site := syntax.NodeSpan(name)
		if _, typed := flow.Values[site]; !typed {
			flow.Values[site] = analysis.ValueExpr{Op: analysis.ContextualElement, Input: recv}
		}
	})
}

func forEachUntypedParameter(fn *gts.Node, lang *gts.Language, bind func(*gts.Node, int)) {
	if name := fn.ChildByFieldName("parameter", lang); name != nil {
		bind(name, 0)
	}
	params := fn.ChildByFieldName("parameters", lang)
	if params == nil {
		return
	}
	index := 0
	for i := 0; i < params.NamedChildCount(); i++ {
		param := params.NamedChild(i)
		if param.Type(lang) == "comment" {
			continue
		}
		pattern := param.ChildByFieldName("pattern", lang)
		if pattern != nil && pattern.Type(lang) == "this" {
			continue
		}
		if param.Type(lang) == "required_parameter" && param.ChildByFieldName("type", lang) == nil && param.ChildByFieldName("value", lang) == nil && pattern != nil {
			bind(pattern, index)
		}
		index++
	}
}
