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
		Constructors: map[Span]int{},
		NonNull:      map[Span]bool{},
		Values:       map[Span]ir.ValueExpr{}, Results: map[Span]ir.ValueExpr{},
		Contexts: map[Span]ir.TypeContext{}, Parameters: map[Span][]ir.ValueExpr{},
		ParameterSites: map[Span][]Span{},
		RestParameters: map[Span]ir.ValueExpr{},
		TypeArguments:  map[Span][]ir.ValueExpr{},
		Arguments:      map[Span][]Span{},
		Elements:       map[Span][]ir.ArrayElement{},
		Literals:       map[Span]ir.ObjectLiteral{},
		Properties:     map[Span]map[string]bool{},
		Indexes:        map[Span][]ir.IndexSignature{},
		Objects:        map[Span]map[string][]int{}, Static: map[Span]bool{},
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
		if _, literal := d.Extension.(functionLiteral); literal {
			f.RecordFunctionLiteral(i)
		}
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
	seenConstructors := map[Span]bool{}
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
			if p.Type != "" {
				param = annotation(p.TypeStartByte, p.TypeEndByte)
			}
			if p.Variadic {
				flow.RestParameters[signature] = param
			} else {
				flow.Parameters[signature] = append(flow.Parameters[signature], param)
				var site Span
				if p.Name != "" {
					site = Span{Start: int(p.NameStartByte), End: int(p.NameEndByte)}
				}
				flow.ParameterSites[signature] = append(flow.ParameterSites[signature], site)
			}
			if p.Type == "" {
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
		replaceable := s.Kind == "method" && s.Name != "constructor" && !strings.HasPrefix(s.Name, "#")
		for _, modifier := range s.Modifiers {
			switch modifier.NodeType {
			case "static":
				flow.Static[signature] = true
			case "get", "set":
				replaceable = false
			}
		}
		if i, ok := members[signature]; ok && replaceable {
			f.Declarations[i].ReplaceableMethod = true
		}
		if len(s.Results) == 1 && s.Name != "" {
			r := s.Results[0]
			flow.Results[signature] = annotation(r.TypeStartByte, r.TypeEndByte)
		}
		if s.Name != "constructor" || flow.Static[signature] {
			continue
		}
		i, ok := members[signature]
		if !ok || f.Declarations[i].Parent < 0 {
			continue
		}
		class := f.Declarations[f.Declarations[i].Parent]
		if class.Kind != "class" {
			continue
		}
		// Overloads require selection even when there is a single implementation.
		if seenConstructors[class.NameSpan] {
			delete(flow.Constructors, class.NameSpan)
		} else if s.NodeType == "method_definition" {
			flow.Constructors[class.NameSpan] = i
		}
		seenConstructors[class.NameSpan] = true
	}
	operand := func(n *gts.Node) Span { return recordOperand(f, lang, n) }
	for _, m := range facts.MemberReferences {
		site := Span{Start: int(m.StartByte), End: int(m.EndByte)}
		selector := Span{Start: int(m.NameStartByte), End: int(m.NameEndByte)}
		recv := f.MemberReceivers[selector]
		flow.Values[site] = ir.ValueExpr{Op: ir.MemberValue, Selector: selector, Input: recv, Name: m.Name}
		receiver := syntax.NodeAtExactRange(root, m.ReceiverStartByte, m.ReceiverEndByte)
		at := operand(receiver)
		if receiver != nil && receiver.Type(lang) == "identifier" {
			name := receiver.Text(f.Source)
			var ctor ir.IntrinsicType
			switch name {
			case "Array":
				ctor = arrayConstructor
			case "JSON":
				ctor = jsonObject
			case "Object":
				ctor = objectConstructor
			case "Promise":
				ctor = promiseConstructor
			}
			if ctor != "" && len(f.Lexical.LookupIn(name, at, ir.ValueSpace)) == 0 {
				flow.Values[at] = ir.ValueExpr{Op: ir.IntrinsicValue, Intrinsic: ctor}
			}
		}
	}
	contexts := map[Span]literalContext{}
	arguments := syntax.ArgumentsByCall(facts.CallArguments)
	// Canopy records the complete new expression and the constructor name separately.
	for _, call := range facts.Calls {
		if call.Kind != "constructor" || call.Name == "" {
			continue
		}
		site := Span{Start: int(call.StartByte), End: int(call.EndByte)}
		at := Span{Start: int(call.NameStartByte), End: int(call.NameEndByte)}
		args := arguments[site]
		if call.Receiver == "" && len(f.Lexical.LookupIn(call.Name, at, ir.ValueSpace)) == 0 {
			if call.Name == "Map" || call.Name == "Set" {
				types.recordCollectionConstruction(standard().library.Applications[call.Name], site, args, contexts)
				continue
			}
			if kind := standardInstance(call.Name); kind != "" {
				flow.Values[site] = ir.ValueExpr{Op: ir.IntrinsicValue, Intrinsic: kind}
				continue
			}
		}
		flow.Values[site] = ir.ValueExpr{Op: ir.ConstructedType, Name: call.Name, Qualifier: call.Receiver, Input: at, Application: site}
		types.recordArguments(site, args)
	}
	// An overload implementation types its own body. Callers can only use
	// the overload declarations, which require separate signature selection.
	type overload struct {
		scope  Span
		name   string
		static bool
	}
	overloads := map[overload]bool{}
	syntax.Walk(root, func(n *gts.Node) {
		span := syntax.NodeSpan(n)
		field := func(key string) *gts.Node { return n.ChildByFieldName(key, lang) }
		types.recordExpressionContext(n)
		switch n.Type(lang) {
		case "enum_assignment":
			if name, value := field("name"), field("value"); name != nil && value != nil {
				if lit, ok := literal(value, lang, f.Source); ok {
					flow.Values[syntax.NodeSpan(name)] = ir.ValueExpr{Op: ir.IntrinsicValue, Intrinsic: ir.IntrinsicType(lit.Kind), Literal: &lit}
				}
			}
		case "update_expression":
			if arg := field("argument"); arg != nil && arg.Type(lang) == "identifier" && !n.HasError() {
				flow.Values[span] = ir.ValueExpr{Op: ir.NumericUpdate, Input: syntax.NodeSpan(arg)}
			}
		case "assignment_expression", "augmented_assignment_expression":
			if n.Type(lang) == "augmented_assignment_expression" {
				op := field("operator")
				if op == nil || n.HasError() {
					return
				}
				switch op.Text(f.Source) {
				case "+=", "-=", "*=", "/=", "%=", "**=":
					if left, right := field("left"), field("right"); left != nil && right != nil && left.Type(lang) == "identifier" {
						flow.Values[span] = ir.ValueExpr{Op: ir.NumericUpdate, Input: syntax.NodeSpan(left), Alternative: operand(right)}
					}
					return
				case "??=":
					if left, right := field("left"), field("right"); left != nil && right != nil {
						flow.NonNull[syntax.NodeSpan(left)] = true
						flow.Values[span] = ir.ValueExpr{Op: ir.ChoiceValue, Input: operand(left), Alternative: operand(right)}
					}
				case "||=", "&&=":
				default:
					return
				}
			}
			left, right := field("left"), field("right")
			if left != nil && right != nil && acceptsContext(right.Type(lang)) {
				switch left.Type(lang) {
				case "identifier", "member_expression", "subscript_expression":
					flow.Contexts[syntax.NodeSpan(right)] = ir.TypeContext{Kind: ir.AssignmentContext, Parent: operand(left)}
				}
			}
		case "as_expression", "type_assertion", "satisfies_expression":
			types.recordAssertion(n, operand, contexts)
		case "type_predicate_annotation", "asserts_annotation":
			types.recordPredicate(n)
		case "tuple_type":
			types.recordTuple(n)
		case "type_parameter":
			// Canopy signatures cover callables. Classes, interfaces and
			// type aliases share the same lexical parameter table.
			name, clause := field("name"), field("constraint")
			if name == nil {
				return
			}
			param, ok := f.Lexical.Parameter(name.Text(f.Source), syntax.NodeSpan(name))
			if !ok {
				return
			}
			// Canopy's parameter facts carry constraints. The grammar
			// exposes the separate default_type on the value field.
			if value := field("value"); value != nil && !value.HasError() {
				types.recordDefault(param, value)
			}
			if clause == nil || clause.HasError() {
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
					delete(flow.ParameterSites, syntax.NodeSpan(name))
					delete(flow.RestParameters, syntax.NodeSpan(name))
				}
			}
		case "required_parameter", "optional_parameter":
			// A returned arrow need not have a named signature. Keep the
			// parameter's own annotation even when its type is unsupported.
			name := field("pattern")
			if name != nil && name.Type(lang) == "this" {
				ann := types.valueType(field("type"))
				types.bindReceiver(syntax.NodeSpan(n.Parent().Parent()), ir.ReceiverBinding{Parameter: &ann})
				return
			}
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
		case "arrow_function", "function_expression":
			// A standalone function value has its own signature and return site.
			if n.HasError() || field("type_parameters") != nil || n.Parent() == nil {
				return
			}
			switch n.Parent().Type(lang) {
			case "arguments", "array", "assignment_expression", "public_field_definition", "return_statement", "parenthesized_expression", "binary_expression", "ternary_expression":
				flow.Values[span] = ir.ValueExpr{Op: ir.FunctionType, Input: span}
				if field("return_type") != nil {
					types.recordFunctionType(n)
				}
			}
		case "object":
			if !n.HasError() {
				flow.Literals[span] = types.objectLiteral(n, members, operand)
				flow.Values[span] = ir.ValueExpr{Op: ir.ObjectValue, Input: span}
			}
		case "interface_declaration":
			if body := field("body"); body != nil && !n.HasError() {
				types.recordProperties(field("name"), body)
				at := syntax.NodeSpan(field("name"))
				if bases := interfaceBases(n, lang); len(bases) != 0 {
					if flow.PropertyBases == nil {
						flow.PropertyBases = map[Span][]Span{}
					}
					flow.PropertyBases[at] = bases
					return
				}
				types.indexSignatures(field("name"), body)
				if flow.Properties[at] != nil && f.Lexical.Generic(at) {
					types.recordObjectMembers(at, body, members)
				}
			}
		case "object_type":
			types.recordProperties(n, n)
			types.indexSignatures(n, n)
			types.recordObjectMembers(span, n, members)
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
				types.bindPattern(n)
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
			init := field("value")
			if !readonly || flow.Static[at] || init == nil {
				return
			}
			// Keep the application site for both local and library constructors.
			// Constructor writes can invalidate this initializer during flow extraction.
			site := syntax.InitializerSite(init, lang)
			switch init.Type(lang) {
			case "identifier", "function_expression", "arrow_function":
				site = operand(init)
			default:
				seed := flow.Values[site]
				constructor := seed.Op == ir.ConstructedType || seed.Op == ir.IntrinsicValue && len(standard().library.Types[seed.Intrinsic].Constructor) > 0
				if field("type") != nil || !constructor {
					return
				}
			}
			if flow.FieldInitializers == nil {
				flow.FieldInitializers = map[Span]Span{}
			}
			flow.FieldInitializers[at] = site
		case "lexical_declaration":
			k := field("kind")
			if k == nil {
				return
			}
			constant := k.Text(f.Source) == "const"
			if !constant && k.Text(f.Source) != "let" {
				return
			}
			for i := 0; i < n.NamedChildCount(); i++ {
				d := n.NamedChild(i)
				name, value := d.ChildByFieldName("name", lang), d.ChildByFieldName("value", lang)
				if name == nil || value == nil {
					continue
				}
				if !constant && name.Type(lang) != "object_pattern" && name.Type(lang) != "array_pattern" {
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
			if n.Parent().Type(lang) != "required_parameter" {
				types.recordReceiver(n)
			}
		case "ternary_expression", "binary_expression":
			yes, no := field("consequence"), field("alternative")
			if n.Type(lang) == "binary_expression" {
				op := field("operator")
				yes, no = field("left"), field("right")
				if op == nil || yes == nil || no == nil || n.HasError() {
					return
				}
				operator := op.Text(f.Source)
				switch operator {
				case "+", "-", "*", "/", "%", "**":
					expr := ir.ValueExpr{Op: ir.ArithmeticValue, Input: operand(yes), Alternative: operand(no)}
					if operator == "+" {
						expr.Op = ir.AddValue
					}
					flow.Values[span] = expr
					return
				case "??", "||", "&&":
				default:
					return
				}
				types.logicalContext(span, operator, yes, no, operand)
				if operator != "??" {
					return
				}
				flow.NonNull[syntax.NodeSpan(yes)] = true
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
		case "optional_chain":
			if parent := n.Parent(); parent != nil {
				if receiver := parent.ChildByFieldName("object", lang); receiver != nil {
					flow.NonNull[syntax.NodeSpan(receiver)] = true
				}
			}
		case "parenthesized_expression", "non_null_expression":
			if n.NamedChildCount() == 1 {
				flow.Values[span] = ir.ValueExpr{Op: ir.AliasValue, Input: operand(n.NamedChild(0))}
				if n.Type(lang) == "non_null_expression" {
					flow.NonNull[span] = true
				}
			}
		case "await_expression":
			if n.NamedChildCount() == 1 {
				flow.Values[span] = ir.ValueExpr{Op: ir.AwaitValue, Name: "then", Input: operand(n.NamedChild(0))}
			}
		case "call_expression":
			fn, site := syntax.CallExpression(n, lang)
			if fn == nil {
				return
			}
			if site != span {
				flow.Values[span] = ir.ValueExpr{Op: ir.AwaitValue, Name: "then", Input: site}
			}
			switch fn.Type(lang) {
			case "call_expression", "parenthesized_expression":
				// The complete expression supplies the signature, including every choice branch.
				flow.Values[site] = ir.ValueExpr{Op: ir.CallResult, Input: syntax.NodeSpan(fn)}
			case "identifier":
				name, at := fn.Text(f.Source), operand(fn)
				if name == "String" && len(f.Lexical.LookupIn(name, at, ir.ValueSpace)) == 0 {
					flow.Values[site] = ir.ValueExpr{Op: ir.IntrinsicValue, Intrinsic: ir.String}
					return
				}
				flow.Values[site] = ir.ValueExpr{Op: ir.CallResult, Name: name, Input: at}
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
			call := flow.Values[site]
			if call.Op == ir.MethodResult && !call.Spread && len(flow.Arguments[site]) == 1 {
				model := standard().library.Types[flow.Values[call.Input].Intrinsic].Methods[call.Name]
				if model.Collect != 0 {
					contexts[flow.Arguments[site][0]] = tupleContext
				}
			}
			// Even a zero-argument call can instantiate default type arguments.
			call.Application = site
			flow.Values[site] = call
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
	types.recordComputedBases()
	if len(flow.TypeDefaults) > 0 {
		types.recordDefaultInputs(facts.Signatures)
	}
	// No single body describes a merged interface.
	for _, group := range f.DeclarationGroups {
		for _, idx := range group {
			delete(flow.ComputedBases, f.Declarations[idx].NameSpan)
			delete(flow.Objects, f.Declarations[idx].NameSpan)
			delete(flow.Properties, f.Declarations[idx].NameSpan)
			delete(flow.PropertyBases, f.Declarations[idx].NameSpan)
			delete(flow.Indexes, f.Declarations[idx].NameSpan)
		}
	}
}

func (r *typeReader) recordObjectMembers(span Span, body *gts.Node, members map[Span]int) {
	objects := r.f.Values.Objects
	// Neighbouring parameters and nested types can declare the same name.
	for i := 0; i < body.NamedChildCount(); i++ {
		m := body.NamedChild(i)
		if m.Type(r.lang) != "property_signature" && m.Type(r.lang) != "method_signature" {
			continue
		}
		if idx, ok := members[syntax.NodeSpan(m.ChildByFieldName("name", r.lang))]; ok {
			if objects[span] == nil {
				objects[span] = map[string][]int{}
			}
			name := r.f.Declarations[idx].Name
			objects[span][name] = append(objects[span][name], idx)
		}
	}
}

// +spec=Holes and spreads cannot be treated as ordinary elements or as an empty literal.
// +link=component://docs/analysis.md#数组元素类型
func recordOperand(f *Facts, lang *gts.Language, n *gts.Node) Span {
	flow := f.Values
	span := syntax.NodeSpan(n)
	if n != nil {
		if nullish(f, lang, n) {
			flow.Values[span] = ir.ValueExpr{Op: ir.IntrinsicValue, Intrinsic: ir.IntrinsicType(n.Text(f.Source))}
			return span
		}
		switch n.Type(lang) {
		case "identifier", "undefined", "shorthand_property_identifier":
			flow.Values[span] = ir.ValueExpr{Op: ir.ValueName, Name: n.Text(f.Source)}
		case "regex":
			flow.Values[span] = ir.ValueExpr{Op: ir.IntrinsicValue, Intrinsic: standardInstance("RegExp")}
		case "string", "template_string":
			flow.Values[span] = ir.ValueExpr{Op: ir.IntrinsicValue, Intrinsic: ir.String}
		}
	}
	return span
}

func arrayElements(n *gts.Node, lang *gts.Language, operand func(*gts.Node) Span) ([]ir.ArrayElement, bool) {
	if n.HasError() {
		return nil, false
	}
	elements := make([]ir.ArrayElement, 0, n.NamedChildCount())
	expectElement := true
	for i := 0; i < n.ChildCount(); i++ {
		child := n.Child(i)
		switch child.Type(lang) {
		case "[", "]", "(", ")", "comment":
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

// +spec=Object rest copies the keys left after extraction. Array rest
// collects positions starting at the binding, including preceding holes.
// +link=component://docs/analysis.md#解构与剩余绑定
func (r *typeReader) bindPattern(n *gts.Node) {
	f, lang, input := r.f, r.lang, syntax.NodeSpan(n)
	bind := func(value *gts.Node, expr ir.ValueExpr) {
		switch value.Type(lang) {
		case "identifier", "shorthand_property_identifier_pattern", "array_pattern", "object_pattern":
			f.Values.Values[syntax.NodeSpan(value)] = expr
		}
	}
	if n.Type(lang) == "array_pattern" {
		for slot, value := range arrayPositions(n, lang) {
			if value == nil {
				continue
			}
			if value.Type(lang) == "rest_pattern" {
				if target := restTarget(value, lang); target != nil {
					bind(target, ir.ValueExpr{Op: ir.BindingSuffix, Input: input, Position: slot})
				}
				return
			}
			bind(value, ir.ValueExpr{Op: ir.BindingElement, Input: input, Position: slot})
		}
		return
	}
	for i := 0; i < n.NamedChildCount(); i++ {
		child := n.NamedChild(i)
		if child.Type(lang) == "rest_pattern" {
			r.bindObjectRest(n, child, i)
			return
		}
		key, value := patternProperty(child, lang)
		if key == nil {
			continue
		}
		f.MemberReceivers[syntax.NodeSpan(key)] = input
		bind(value, ir.ValueExpr{Op: ir.MemberValue, Name: key.Text(f.Source), Selector: syntax.NodeSpan(key), Input: input})
	}
}

func restTarget(n *gts.Node, lang *gts.Language) *gts.Node {
	for i := 0; i < n.NamedChildCount(); i++ {
		child := n.NamedChild(i)
		if child.Type(lang) != "comment" {
			return child
		}
	}
	return nil
}

// A renamed binding or a default still consumes the original key.
// An unknown computed key could remove any member of the copy.
func (r *typeReader) bindObjectRest(pattern, rest *gts.Node, count int) {
	target := restTarget(rest, r.lang)
	if target == nil || target.Type(r.lang) != "identifier" || pattern.HasError() {
		return
	}
	var filter ir.MemberFilter
	for i := 0; i < count; i++ {
		key := pattern.NamedChild(i)
		switch key.Type(r.lang) {
		case "comment":
			continue
		case "pair_pattern":
			key = key.ChildByFieldName("key", r.lang)
		case "object_assignment_pattern":
			key = key.ChildByFieldName("left", r.lang)
		}
		name, ok := objectKey(key, r.lang, r.f.Source)
		if !ok {
			return
		}
		filter.Names = append(filter.Names, name)
	}
	at := syntax.NodeSpan(target)
	flow := r.f.Values
	flow.Literals[at] = ir.ObjectLiteral{Spreads: []Span{syntax.NodeSpan(pattern)}, Filter: &filter}
	flow.Values[at] = ir.ValueExpr{Op: ir.ObjectValue, Input: at}
}

func forEachUntypedParameter(fn *gts.Node, lang *gts.Language, bind func(*gts.Node, int)) bool {
	if name := fn.ChildByFieldName("parameter", lang); name != nil {
		bind(name, 0)
		return true
	}
	params := fn.ChildByFieldName("parameters", lang)
	if params == nil {
		return false
	}
	implicit := true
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
		} else {
			implicit = false
		}
		index++
	}
	return implicit
}
