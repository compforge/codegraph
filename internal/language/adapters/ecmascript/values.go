package ecmascript

import (
	"strconv"
	"strings"

	gts "github.com/odvcencio/gotreesitter"
	canopy "m31labs.dev/canopy/pkg/facts"

	"github.com/compforge/codegraph/internal/frontend/syntax"
	"github.com/compforge/codegraph/internal/ir"
)

// +spec=Value flow uses the written annotation site, never the scope of a subsequent selector.
// +link=component://docs/languages.md
func extractValues(f *Facts, tree *gts.Tree, facts canopy.FactSet) {
	if f.Language == "javascript" {
		return
	}
	lang, root := tree.Language(), tree.RootNode()
	flow := &ir.ValueFlow{
		Values: map[Span]ir.ValueExpr{}, Results: map[Span]ir.ValueExpr{},
		Contexts: map[Span]ir.TypeContext{}, Parameters: map[Span][]ir.ValueExpr{},
		TypeArguments: map[Span][]ir.ValueExpr{},
		Arguments:     map[Span][]Span{},
		Elements:      map[Span][]ir.ArrayElement{},
		Literals:      map[Span]ir.ObjectLiteral{},
		Properties:    map[Span]map[string]bool{},
		Indexes:       map[Span][]ir.IndexSignature{},
		Objects:       map[Span]map[string][]int{}, Static: map[Span]bool{},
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
			if len(fact.Operands) == 1 {
				flow.Values[at] = types.valueType(types.node(fact.Operands[0]))
			}
		case "generic_type":
			// Each application owns its operands. Nested applications are indexed
			// independently, without recursively expanding their arguments.
			args := make([]ir.ValueExpr, len(fact.Operands))
			for i, arg := range fact.Operands {
				args[i] = types.valueType(types.node(arg))
			}
			flow.TypeArguments[Span{Start: int(fact.StartByte), End: int(fact.EndByte)}] = args
		}
	}
	// Call operands come from the same detached ranges used for type references.
	for _, call := range f.Calls {
		for _, at := range call.TypeArguments {
			node := syntax.NodeAtExactRange(root, uint32(at.Start), uint32(at.End))
			flow.TypeArguments[call.Span] = append(flow.TypeArguments[call.Span], types.valueType(node))
		}
	}
	members := map[Span]int{}
	for i, d := range f.Declarations {
		if d.Kind == "property" || d.Kind == "method" {
			members[d.NameSpan] = i
		}
	}
	annotation := func(start, end uint32) ir.ValueExpr {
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
		for _, p := range s.TypeParameters {
			if p.Type == "" {
				continue
			}
			at := Span{Start: int(p.NameStartByte), End: int(p.NameEndByte)}
			if param, ok := f.Lexical.Parameter(p.Name, at); ok {
				types.recordBound(param, annotation(p.TypeStartByte, p.TypeEndByte))
			}
		}
		for _, p := range s.Parameters {
			// TypeScript's explicit this parameter has no argument position.
			if p.Name == "this" || p.Name == "" && p.Type != "" && isThisParameter(root, lang, p) {
				continue
			}
			var param ir.ValueExpr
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
		if n != nil && (n.Type(lang) == "identifier" || n.Type(lang) == "shorthand_property_identifier") {
			flow.Values[span] = ir.ValueExpr{Op: ir.ValueName, Name: n.Text(f.Source)}
		}
		return span
	}
	for _, m := range facts.MemberReferences {
		site := Span{Start: int(m.StartByte), End: int(m.EndByte)}
		selector := Span{Start: int(m.NameStartByte), End: int(m.NameEndByte)}
		recv := f.MemberReceivers[selector]
		flow.Values[site] = ir.ValueExpr{Op: ir.MemberValue, Selector: selector, Input: recv, Name: m.Name}
		receiver := syntax.NodeAtExactRange(root, m.ReceiverStartByte, m.ReceiverEndByte)
		at := operand(receiver)
		if receiver != nil && receiver.Type(lang) == "identifier" && receiver.Text(f.Source) == "Object" && len(f.Lexical.LookupIn("Object", at, ir.ValueSpace)) == 0 {
			flow.Values[at] = ir.ValueExpr{Op: ir.IntrinsicValue, Intrinsic: objectConstructor}
		}
	}
	// Canopy records the complete new expression and the constructor name separately.
	for _, call := range facts.Calls {
		if call.Kind == "constructor" && call.Name != "" {
			site := Span{Start: int(call.StartByte), End: int(call.EndByte)}
			at := Span{Start: int(call.NameStartByte), End: int(call.NameEndByte)}
			if call.Name == "Map" && call.Receiver == "" && len(flow.TypeArguments[site]) == 2 && len(f.Lexical.LookupIn("Map", at, ir.ValueSpace)) == 0 {
				flow.Values[site] = ir.ValueExpr{Op: ir.IntrinsicValue, Intrinsic: mapType, Application: site}
				continue
			}
			constructed := ir.ValueExpr{Op: ir.ConstructedType, Name: call.Name, Qualifier: call.Receiver, Input: at}
			if len(flow.TypeArguments[site]) != 0 {
				constructed.Application = site
			}
			flow.Values[site] = constructed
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
	contexts := map[Span]literalContext{}
	syntax.Walk(root, func(n *gts.Node) {
		span := syntax.NodeSpan(n)
		field := func(key string) *gts.Node { return n.ChildByFieldName(key, lang) }
		types.recordExpressionContext(n)
		switch n.Type(lang) {
		case "as_expression", "type_assertion", "satisfies_expression":
			types.recordAssertion(n, operand, contexts)
		case "type_predicate_annotation":
			types.recordPredicate(n)
		case "tuple_type":
			types.recordTuple(n)
		case "type_parameter":
			// Canopy signatures cover callables. Classes, interfaces and
			// type aliases share the same lexical parameter table.
			name, clause := field("name"), field("constraint")
			if name == nil || clause == nil || clause.HasError() {
				return
			}
			param, ok := f.Lexical.Parameter(name.Text(f.Source), syntax.NodeSpan(name))
			if !ok {
				return
			}
			if _, exists := flow.TypeBounds[param.BoundKey()]; exists {
				return
			}
			for i := 0; i < clause.NamedChildCount(); i++ {
				child := clause.NamedChild(i)
				if child.Type(lang) != "comment" {
					types.recordBound(param, types.valueType(child))
					break
				}
			}
		case "extends_clause":
			// Class heritage spells the base value and type arguments as siblings.
			base, args := field("value"), field("type_arguments")
			if base == nil || args == nil || args.HasError() {
				return
			}
			at := Span{Start: int(base.StartByte()), End: int(args.EndByte())}
			types.recordTypeArguments(at, args)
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
				flow.Values[at] = ir.ValueExpr{Op: ir.DefaultValue, Input: operand(init)}
			}
		case "function_type":
			types.recordFunctionType(n)
		case "object", "arrow_function", "function_expression":
			if n.Type(lang) == "object" && !n.HasError() {
				flow.Literals[span] = types.objectLiteral(n, members, operand)
				flow.Values[span] = ir.ValueExpr{Op: ir.ObjectValue, Input: span}
			}
		case "interface_declaration":
			if body := field("body"); body != nil && !n.HasError() && !hasBase(n, lang) {
				types.recordProperties(field("name"), body)
				types.indexSignatures(field("name"), body)
			}
		case "object_type":
			types.recordProperties(n, n)
			types.indexSignatures(n, n)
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
				iteration := ir.SyncIteration
				for i := 0; i < n.ChildCount() && n.Child(i).StartByte() < k.StartByte(); i++ {
					if n.Child(i).Type(lang) == "await" {
						iteration = ir.SyncIteration | ir.AsyncIteration | ir.AwaitYield
						break
					}
				}
				flow.Values[syntax.NodeSpan(left)] = ir.ValueExpr{Op: ir.IterationValue, Iteration: iteration, Input: operand(right)}
			}
		case "object_pattern", "array_pattern":
			if flow.HasOperand(span) {
				bindPattern(f, lang, n)
			}
		case "property_signature", "public_field_definition":
			if name := field("name"); name != nil && optionalMember(n, lang) {
				at := syntax.NodeSpan(name)
				expr := flow.Values[at]
				expr.Optional = true
				flow.Values[at] = expr
			}
			if n.Type(lang) == "property_signature" {
				return
			}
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
				if seed := flow.Values[syntax.InitializerSite(field("value"), lang)]; seed.Op == ir.ConstructedType {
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
					flow.Values[at] = ir.ValueExpr{Op: ir.AliasValue, Input: operand(value)}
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
				flow.Values[span] = ir.ValueExpr{Op: ir.AliasValue, Input: operand(yes), Nullable: true}
			} else {
				flow.Values[span] = ir.ValueExpr{Op: ir.ChoiceValue, Input: operand(yes), Alternative: operand(no)}
			}
		case "parenthesized_expression", "non_null_expression":
			if n.NamedChildCount() == 1 {
				flow.Values[span] = ir.ValueExpr{Op: ir.AliasValue, Input: operand(n.NamedChild(0))}
			}
		case "await_expression":
			if n.NamedChildCount() == 1 {
				flow.Values[span] = ir.ValueExpr{Op: ir.AwaitValue, Input: operand(n.NamedChild(0))}
			}
		case "call_expression":
			fn, site := syntax.CallExpression(n, lang)
			if fn == nil {
				return
			}
			if site != span {
				flow.Values[span] = ir.ValueExpr{Op: ir.AwaitValue, Input: site}
			}
			switch fn.Type(lang) {
			case "identifier":
				flow.Values[site] = ir.ValueExpr{Op: ir.CallResult, Name: fn.Text(f.Source), Input: operand(fn)}
			case "member_expression":
				member := flow.Values[syntax.NodeSpan(fn)]
				if member.Op != ir.MemberValue {
					return
				}
				flow.Values[site] = ir.ValueExpr{Op: ir.MethodResult, Selector: member.Selector, Input: member.Input, Name: member.Name}
			default:
				return
			}
			types.recordArguments(site, arguments[span])
			if len(flow.TypeArguments[site]) != 0 || len(flow.Arguments[site]) != 0 || flow.Contexts[site].Kind != 0 {
				call := flow.Values[site]
				call.Application = site
				flow.Values[site] = call
			}
		case "array":
			if elements, ok := arrayElements(n, lang, operand); ok {
				flow.Elements[span] = elements
				flow.Values[span] = ir.ValueExpr{Op: ir.ArrayValue}
			}
		case "number":
			if !strings.HasSuffix(n.Text(f.Source), "n") {
				flow.Values[span] = ir.ValueExpr{Op: ir.IntrinsicValue, Intrinsic: ir.Number}
			}
		case "subscript_expression":
			if idx := field("index"); idx != nil && !n.HasError() {
				expr := ir.ValueExpr{Op: ir.ElementValue, Input: operand(field("object")), Selector: operand(idx)}
				if idx.Type(lang) == "string" {
					if key, ok := literal(idx, lang, f.Source); ok && key.Value != "" {
						expr.Op, expr.Name = ir.MemberValue, key.Value
					}
				}
				if idx.Type(lang) == "number" {
					if pos, err := strconv.Atoi(idx.Text(f.Source)); err == nil && pos >= 0 {
						expr.Op, expr.Position = ir.IndexedValue, pos
					}
				}
				flow.Values[span] = expr
			}
		}
		if contexts[span] != 0 {
			types.recordLiteralContext(n, span, contexts)
		}
	})
	// No single body describes a merged interface.
	for _, group := range f.DeclarationGroups {
		for _, idx := range group {
			delete(flow.Properties, f.Declarations[idx].NameSpan)
			delete(flow.Indexes, f.Declarations[idx].NameSpan)
		}
	}
}

// +spec=Holes and spreads cannot be treated as ordinary elements or as an empty literal.
// +link=component://docs/analysis.md#数组元素类型
func arrayElements(n *gts.Node, lang *gts.Language, operand func(*gts.Node) Span) ([]ir.ArrayElement, bool) {
	if n.HasError() {
		return nil, false
	}
	elements := make([]ir.ArrayElement, 0, n.NamedChildCount())
	expectElement := true
	for i := 0; i < n.ChildCount(); i++ {
		child := n.Child(i)
		switch child.Type(lang) {
		case "[", "]", "comment":
		case ",":
			if expectElement {
				return nil, false
			}
			expectElement = true
		case "spread_element":
			if child.NamedChildCount() != 1 {
				return nil, false
			}
			elements = append(elements, ir.ArrayElement{Span: operand(child.NamedChild(0)), Spread: true})
			expectElement = false
		default:
			elements = append(elements, ir.ArrayElement{Span: operand(child)})
			expectElement = false
		}
	}
	return elements, true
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
	bind := func(value *gts.Node, expr ir.ValueExpr) {
		switch value.Type(lang) {
		case "identifier", "shorthand_property_identifier_pattern", "array_pattern", "object_pattern":
			f.Values.Values[syntax.NodeSpan(value)] = expr
		}
	}
	if n.Type(lang) == "array_pattern" {
		for slot, value := range arrayPositions(n, lang) {
			if value != nil {
				bind(value, ir.ValueExpr{Op: ir.BindingElement, Input: input, Position: slot})
			}
		}
		return
	}
	for i := 0; i < n.NamedChildCount(); i++ {
		key, value := patternProperty(n.NamedChild(i), lang)
		if key == nil {
			continue
		}
		f.MemberReceivers[syntax.NodeSpan(key)] = input
		bind(value, ir.ValueExpr{Op: ir.MemberValue, Name: key.Text(f.Source), Selector: syntax.NodeSpan(key), Input: input})
	}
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
