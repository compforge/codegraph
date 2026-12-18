package ecmascript

import (
	"github.com/compforge/codegraph/internal/language/syntax"
	"github.com/compforge/codegraph/internal/semantic"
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
	flow := &semantic.ValueFlow{
		Values: map[Span]semantic.ValueExpr{}, Results: map[Span]semantic.ValueExpr{},
		Contexts: map[Span]semantic.ParameterContext{}, Parameters: map[Span][]semantic.ValueExpr{},
		TypeParameters: map[Span][]string{}, TypeArguments: map[Span][]semantic.ValueExpr{},
		Objects: map[Span]map[string][]int{}, Static: map[Span]bool{},
	}
	f.Values = flow
	types := typeReader{f: f, lang: lang, root: root, expressions: make(map[Span]*canopy.TypeExpressionFact, len(facts.TypeExpressions))}
	for i := range facts.TypeExpressions {
		fact := &facts.TypeExpressions[i]
		types.expressions[Span{Start: int(fact.StartByte), End: int(fact.EndByte)}] = fact
	}
	for _, fact := range facts.TypeExpressions {
		if fact.Incomplete || len(fact.Operands) == 0 {
			continue
		}
		at := Span{Start: int(fact.NameStartByte), End: int(fact.NameEndByte)}
		switch fact.NodeType {
		case "type_alias_declaration":
			types.recordDomain(at, &fact)
			if len(fact.Operands) == 1 {
				flow.Values[at] = types.valueType(types.node(fact.Operands[0]))
			}
		case "generic_type":
			// Each application owns its operands. Nested applications are indexed
			// independently, without recursively expanding their arguments.
			args := make([]semantic.ValueExpr, len(fact.Operands))
			for i, arg := range fact.Operands {
				args[i] = types.valueType(types.node(arg))
			}
			flow.TypeArguments[Span{Start: int(fact.StartByte), End: int(fact.EndByte)}] = args
		}
	}
	members := map[Span]int{}
	for i, d := range f.Declarations {
		if d.Kind == "property" || d.Kind == "method" {
			members[d.NameSpan] = i
		}
	}
	annotation := func(start, end uint32) semantic.ValueExpr {
		return types.valueType(syntax.NodeAtExactRange(root, start, end))
	}
	for _, d := range facts.Declarations {
		if d.Type != "" {
			at := Span{Start: int(d.NameStartByte), End: int(d.NameEndByte)}
			flow.Values[at] = annotation(d.TypeStartByte, d.TypeEndByte)
		}
	}
	for _, s := range facts.Signatures {
		signature := Span{Start: int(s.NameStartByte), End: int(s.NameEndByte)}
		for _, p := range s.Parameters {
			// TypeScript's explicit this parameter has no argument position.
			if p.Name == "this" || p.Name == "" && p.Type != "" && isThisParameter(root, lang, p) {
				continue
			}
			var param semantic.ValueExpr
			if p.Type != "" && !p.Variadic {
				param = types.valueType(syntax.NodeAtExactRange(root, p.TypeStartByte, p.TypeEndByte))
			}
			flow.Parameters[signature] = append(flow.Parameters[signature], param)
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
			flow.Values[at] = param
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
			flow.Values[span] = semantic.ValueExpr{Op: semantic.ValueName, Name: n.Text(f.Source)}
		}
		return span
	}
	for _, m := range facts.MemberReferences {
		site := Span{Start: int(m.StartByte), End: int(m.EndByte)}
		selector := Span{Start: int(m.NameStartByte), End: int(m.NameEndByte)}
		recv := f.MemberReceivers[selector]
		flow.Values[site] = semantic.ValueExpr{Op: semantic.MemberValue, Selector: selector, Input: recv, Name: m.Name}
		operand(syntax.NodeAtExactRange(root, m.ReceiverStartByte, m.ReceiverEndByte))
	}
	// Canopy records the complete new expression and the constructor name separately.
	for _, call := range facts.Calls {
		if call.Kind == "constructor" && call.Name != "" {
			site := Span{Start: int(call.StartByte), End: int(call.EndByte)}
			flow.Values[site] = semantic.ValueExpr{
				Op: semantic.ConstructedType, Name: call.Name, Qualifier: call.Receiver,
				Input: Span{Start: int(call.NameStartByte), End: int(call.NameEndByte)},
			}
		}
	}
	// An overload implementation types its own body. Callers can only use
	// the overload declarations, which require separate signature selection.
	type overload struct {
		scope  Span
		name   string
		static bool
	}
	overloads := map[overload]bool{}
	arguments := syntax.ArgumentsByCall(facts.CallArguments)
	syntax.Walk(root, func(n *gts.Node) {
		span := syntax.NodeSpan(n)
		field := func(key string) *gts.Node { return n.ChildByFieldName(key, lang) }
		switch n.Type(lang) {
		case "extends_clause":
			// Class heritage spells the base value and type arguments as siblings.
			base, args := field("value"), field("type_arguments")
			if base == nil || args == nil || args.HasError() {
				return
			}
			at := Span{Start: int(base.StartByte()), End: int(args.EndByte())}
			for i := 0; i < args.NamedChildCount(); i++ {
				arg := args.NamedChild(i)
				if arg.Type(lang) != "comment" {
					flow.TypeArguments[at] = append(flow.TypeArguments[at], types.valueType(arg))
				}
			}
		case "interface_declaration", "class_declaration":
			if params := field("type_parameters"); params != nil {
				at := syntax.NodeSpan(field("name"))
				for i := 0; i < params.NamedChildCount(); i++ {
					if name := params.NamedChild(i).ChildByFieldName("name", lang); name != nil {
						flow.TypeParameters[at] = append(flow.TypeParameters[at], name.Text(f.Source))
					}
				}
			}
		case "function_signature", "method_signature", "function_declaration", "method_definition":
			scope, name := n.Parent(), field("name")
			if scope == nil || name == nil {
				return
			}
			if n.Type(lang) == "method_signature" && scope.Type(lang) != "class_body" {
				return
			}
			if scope.Type(lang) == "export_statement" {
				scope = scope.Parent()
			}
			key := overload{syntax.NodeSpan(scope), name.Text(f.Source), flow.Static[syntax.NodeSpan(name)]}
			switch n.Type(lang) {
			case "function_signature", "method_signature":
				overloads[key] = true
			default:
				if overloads[key] {
					delete(flow.Parameters, syntax.NodeSpan(name))
				}
			}
		case "required_parameter", "optional_parameter":
			// A returned arrow need not have a named signature. Keep the
			// parameter's own annotation even when its type is unsupported.
			name := field("pattern")
			if name == nil || name.Type(lang) != "identifier" {
				return
			}
			at := syntax.NodeSpan(name)
			if _, typed := flow.Values[at]; typed {
				return
			}
			if ann := field("type"); ann != nil {
				flow.Values[at] = types.valueType(ann)
			} else if init := field("value"); init != nil {
				flow.Values[at] = semantic.ValueExpr{Op: semantic.AliasValue, Input: operand(init)}
			}
		case "property_signature":
			types.recordLiterals(n)
		case "function_type":
			types.recordFunctionType(n)
		case "object", "arrow_function", "function_expression":
			types.recordAnnotatedContext(n)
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
				flow.Values[syntax.NodeSpan(left)] = semantic.ValueExpr{Op: semantic.ContextualElement, Input: operand(right)}
			}
		case "object_pattern", "array_pattern":
			if flow.HasOperand(span) {
				bindPattern(f, lang, n)
			}
		case "public_field_definition":
			types.recordLiterals(n)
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
				if seed := flow.Values[syntax.InitializerSite(field("value"), lang)]; seed.Op == semantic.ConstructedType {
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
					flow.Values[at] = types.valueType(ann)
				} else {
					flow.Values[at] = semantic.ValueExpr{Op: semantic.AliasValue, Input: operand(value)}
				}
			}
		case "this":
			if receiver, ok := classReceiver(n, lang); ok {
				flow.Values[span] = receiver
			}
		case "ternary_expression", "binary_expression":
			yes, no := field("consequence"), field("alternative")
			if n.Type(lang) == "binary_expression" {
				if op := field("operator"); op == nil || op.Text(f.Source) != "??" {
					return
				}
				yes, no = field("left"), field("right")
			}
			if yes == nil || no == nil {
				return
			}
			if nullish(f, lang, yes) {
				yes, no = no, yes
			}
			if nullish(f, lang, no) {
				flow.Values[span] = semantic.ValueExpr{Op: semantic.AliasValue, Input: operand(yes), Nullable: true}
			} else {
				flow.Values[span] = semantic.ValueExpr{Op: semantic.ChoiceValue, Input: operand(yes), Alternative: operand(no)}
			}
		case "parenthesized_expression", "non_null_expression":
			if n.NamedChildCount() == 1 {
				flow.Values[span] = semantic.ValueExpr{Op: semantic.AliasValue, Input: operand(n.NamedChild(0))}
			}
		case "await_expression":
			if n.NamedChildCount() == 1 {
				flow.Values[span] = semantic.ValueExpr{Op: semantic.AwaitValue, Input: operand(n.NamedChild(0))}
			}
		case "call_expression":
			fn, site := syntax.CallExpression(n, lang)
			if fn == nil {
				return
			}
			if site != span {
				flow.Values[span] = semantic.ValueExpr{Op: semantic.AwaitValue, Input: site}
			}
			switch fn.Type(lang) {
			case "identifier":
				flow.Values[site] = semantic.ValueExpr{Op: semantic.CallResult, Name: fn.Text(f.Source), Input: syntax.NodeSpan(fn)}
			case "member_expression":
				member := flow.Values[syntax.NodeSpan(fn)]
				if member.Op != semantic.MemberValue {
					return
				}
				name, recv := member.Name, member.Input
				flow.Values[site] = semantic.ValueExpr{Op: semantic.MethodResult, Selector: member.Selector, Input: recv, Name: name, ArrayResult: arrayResult(name)}
			default:
				return
			}
			types.recordArguments(n, site, arguments[span])
		case "subscript_expression":
			if idx := field("index"); idx != nil && idx.Type(lang) == "number" {
				flow.Values[span] = semantic.ValueExpr{Op: semantic.ElementValue, Input: operand(field("object"))}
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
		expr := semantic.ValueExpr{Op: semantic.ElementValue, Input: input}
		if n.Type(lang) == "object_pattern" {
			var key *gts.Node
			key, value = patternProperty(child, lang)
			if key == nil {
				continue
			}
			f.MemberReceivers[syntax.NodeSpan(key)] = input
			expr.Op, expr.Name, expr.Selector = semantic.MemberValue, key.Text(f.Source), syntax.NodeSpan(key)
		}
		switch value.Type(lang) {
		case "identifier", "shorthand_property_identifier_pattern", "array_pattern", "object_pattern":
			f.Values.Values[syntax.NodeSpan(value)] = expr
		}
	}
}

// These operations only apply to a receiver proven to be an array during binding.
func arrayResult(name string) semantic.ValueOp {
	switch name {
	case "filter", "slice", "sort", "toSorted", "reverse", "toReversed":
		return semantic.AliasValue
	case "find", "findLast", "at", "pop", "shift":
		return semantic.ElementValue
	}
	return 0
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
