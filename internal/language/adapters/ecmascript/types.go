package ecmascript

import (
	"slices"
	"strconv"
	"strings"

	gts "github.com/odvcencio/gotreesitter"
	canopy "m31labs.dev/canopy/pkg/facts"

	"github.com/compforge/codegraph/internal/frontend/syntax"
	"github.com/compforge/codegraph/internal/ir"
)

// The index belongs to one extraction. Only detached value expressions reach binding.
type typeReader struct {
	f           *Facts
	lang        *gts.Language
	root        *gts.Node
	expressions map[Span]*canopy.TypeExpressionFact
}

// +spec=A filtered base is a type expression. Recording a direct edge
// to the operand would expose members that the filter explicitly hid.
// +link=component://docs/analysis.md#接收者绑定
func (r *typeReader) recordComputedBases() {
	f := r.f
	if len(f.TypeRelations) == 0 {
		return
	}
	count := map[int]int{}
	for _, h := range f.TypeRelations {
		if h.Kind == "extends" {
			count[h.Owner]++
		}
	}
	for i, h := range f.TypeRelations {
		if h.Blocked || h.Kind != "extends" || h.Module != "" || count[h.Owner] != 1 || f.Declarations[h.Owner].Kind != "interface" {
			continue
		}
		op, _ := typeOperator(h.Name)
		if op != ir.PickType && op != ir.OmitType {
			continue
		}
		expr := r.valueType(syntax.NodeAtExactRange(r.root, uint32(h.Start), uint32(h.End)))
		if expr.Expression == nil || expr.Expression.Operator != op {
			continue
		}
		if f.Values.ComputedBases == nil {
			f.Values.ComputedBases = map[Span]ir.ValueExpr{}
		}
		f.Values.ComputedBases[f.Declarations[h.Owner].NameSpan] = expr
		f.TypeRelations[i].Blocked = true
	}
}

func (r *typeReader) recordBound(p ir.TypeParameter, bound ir.ValueExpr) {
	flow := r.f.Values
	if flow.TypeBounds == nil {
		flow.TypeBounds = map[ir.ExpressionKey]ir.ValueExpr{}
	}
	flow.TypeBounds[p.BoundKey()] = bound
}

func (r *typeReader) recordDefault(param ir.TypeParameter, clause *gts.Node) {
	flow := r.f.Values
	if flow.TypeDefaults == nil {
		flow.TypeDefaults = map[Span][]ir.TypeParameterDefault{}
	}
	site := param.Owner.Span
	for i := 0; i < clause.NamedChildCount(); i++ {
		child := clause.NamedChild(i)
		if child.Type(r.lang) == "comment" {
			continue
		}
		slots := flow.TypeDefaults[site]
		for len(slots) <= param.Slot {
			slots = append(slots, ir.TypeParameterDefault{})
		}
		slots[param.Slot] = ir.TypeParameterDefault{Site: syntax.NodeSpan(child), Template: r.valueType(child)}
		flow.TypeDefaults[site] = slots
		return
	}
}

// The constraint collector handles projections it can prove. Retain
// input positions even for patterns it cannot invert, such as T | number.
func (r *typeReader) recordDefaultInputs(signatures []canopy.SignatureFact) {
	owners := make(map[Span]Span, len(r.f.Values.Constructors))
	for class, i := range r.f.Values.Constructors {
		owners[r.f.Declarations[i].NameSpan] = class
	}
	for _, sig := range signatures {
		owner := Span{Start: int(sig.NameStartByte), End: int(sig.NameEndByte)}
		if class, ok := owners[owner]; ok {
			owner = class
		}
		defaults := r.f.Values.TypeDefaults[owner]
		if len(defaults) == 0 {
			continue
		}
		slot := 0
		for _, p := range sig.Parameters {
			if p.Name == "this" || p.Name == "" && p.Type != "" && isThisParameter(r.root, r.lang, p) {
				continue
			}
			if p.Type != "" {
				node := syntax.NodeAtExactRange(r.root, p.TypeStartByte, p.TypeEndByte)
				syntax.Walk(node, func(n *gts.Node) {
					if n.Type(r.lang) != "type_identifier" {
						return
					}
					param, ok := r.f.Lexical.Parameter(n.Text(r.f.Source), syntax.NodeSpan(n))
					if !ok || param.Owner.Span != owner || param.Slot >= len(defaults) {
						return
					}
					d := &defaults[param.Slot]
					if len(d.Inputs) == 0 || d.Inputs[len(d.Inputs)-1] != slot {
						d.Inputs = append(d.Inputs, slot)
					}
				})
			}
			slot++
		}
	}
}

func (r *typeReader) node(op canopy.TypeOperand) *gts.Node {
	return syntax.NodeAtExactRange(r.root, op.StartByte, op.EndByte)
}

// Follow only direct union branches and parentheses. An unsupported leaf is
// still an alternative, even when other branches have known literal values.
func (r *typeReader) alternatives(operands ...canopy.TypeOperand) []canopy.TypeOperand {
	stack := slices.Clone(operands)
	slices.Reverse(stack)
	var leaves []canopy.TypeOperand
	for len(stack) != 0 {
		last := len(stack) - 1
		next := stack[last]
		stack = stack[:last]
		if next.NodeType != "union_type" && next.NodeType != "parenthesized_type" {
			leaves = append(leaves, next)
			continue
		}
		fact := r.expressions[Span{Start: int(next.StartByte), End: int(next.EndByte)}]
		if fact == nil || fact.Incomplete {
			return nil
		}
		for i := len(fact.Operands) - 1; i >= 0; i-- {
			stack = append(stack, fact.Operands[i])
		}
	}
	return leaves
}

// Canopy exposes union operands directly. Until it also emits intersection
// facts, detach their named operands from the same syntax tree.
func (r *typeReader) intersection(n *gts.Node) []ir.ValueExpr {
	if n.HasError() {
		return nil
	}
	var parts []ir.ValueExpr
	stack := []*gts.Node{n}
	for len(stack) > 0 {
		current := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		switch current.Type(r.lang) {
		case "intersection_type":
			for i := current.NamedChildCount() - 1; i >= 0; i-- {
				stack = append(stack, current.NamedChild(i))
			}
		case "comment":
		default:
			parts = append(parts, r.valueType(current))
		}
	}
	return parts
}

// +spec=Unknown keys can change both inclusion and exclusion. Only a complete literal set provides a member restriction.
// +link=component://docs/languages.md
func (r *typeReader) memberKeys(op canopy.TypeOperand) []string {
	var names []string
	for _, leaf := range r.alternatives(op) {
		if leaf.StringValue == nil {
			return nil
		}
		names = append(names, *leaf.StringValue)
	}
	return names
}

func (r *typeReader) valueType(n *gts.Node) ir.ValueExpr {
	var v ir.ValueExpr
	f, lang := r.f, r.lang
	for n != nil {
		fact := r.expressions[syntax.NodeSpan(n)]
		if fact != nil && fact.Incomplete {
			return ir.ValueExpr{}
		}
		switch n.Type(lang) {
		case "union_type":
			if fact == nil {
				return ir.ValueExpr{}
			}
			var parts []*gts.Node
			for _, op := range r.alternatives(fact.Operands...) {
				if op.NodeType == "literal_type" {
					switch string(f.Source[op.StartByte:op.EndByte]) {
					case "null", "undefined":
						v.Nullable = true
						continue
					}
				}
				parts = append(parts, r.node(op))
			}
			switch len(parts) {
			case 0:
				return ir.ValueExpr{}
			case 1:
				n = parts[0]
				continue
			}
			v.Op, v.Input = ir.CompoundType, syntax.NodeSpan(n)
			v.Compound = &ir.Composition[ir.ValueExpr]{Kind: ir.Union}
			for _, part := range parts {
				v.Compound.Parts = append(v.Compound.Parts, r.valueType(part))
			}
			return v
		case "intersection_type":
			v.Op, v.Input = ir.CompoundType, syntax.NodeSpan(n)
			v.Compound = &ir.Composition[ir.ValueExpr]{Kind: ir.Intersection, Parts: r.intersection(n)}
			return v
		case "parenthesized_type", "type_annotation":
			if fact == nil || len(fact.Operands) != 1 {
				return ir.ValueExpr{}
			}
			n = r.node(fact.Operands[0])
			continue
		case "conditional_type":
			if !r.conditional(n, &v) {
				return ir.ValueExpr{}
			}
			return v
		case "lookup_type":
			base, operation := indexedType(n, lang, f.Source)
			if operation == nil {
				return ir.ValueExpr{}
			}
			v.Op, v.Expression, v.Application = ir.ComputedType, operation, syntax.NodeSpan(n)
			if _, recorded := f.Values.TypeArguments[v.Application]; !recorded {
				f.Values.TypeArguments[v.Application] = []ir.ValueExpr{r.valueType(base)}
			}
			return v
		case "tuple_type":
			if n.HasError() {
				return ir.ValueExpr{}
			}
			v.Op, v.Intrinsic, v.Application = ir.IntrinsicValue, ir.Tuple, syntax.NodeSpan(n)
			return v
		case "readonly_type":
		case "array_type":
			if v.Presence != ir.DeclaredPresence {
				return ir.ValueExpr{}
			}
			v.Layers = append(v.Layers, ir.ArrayLayer)
		case "generic_type":
			n = r.generic(fact, &v)
			if v.Op != 0 {
				return v
			}
			continue
		case "type_query":
			// Keep the value operand of typeof separate from ordinary type names.
			if n.HasError() || n.NamedChildCount() != 1 {
				return ir.ValueExpr{}
			}
			return r.typeQuery(n.NamedChild(0), v)
		case "function_type":
			v.Op, v.Input = ir.FunctionType, syntax.NodeSpan(n)
			return v
		case "object_type":
			v.Op, v.Input = ir.ObjectType, syntax.NodeSpan(n)
			return v
		case "undefined", "null":
			v.Op, v.Intrinsic = ir.IntrinsicValue, ir.IntrinsicType(n.Type(lang))
			return v
		case "literal_type", "string", "number", "true", "false":
			// Exact ranges may select the token inside its literal_type wrapper.
			if n.Type(lang) == "literal_type" && n.NamedChildCount() == 1 {
				n = n.NamedChild(0)
				continue
			}
			lit, ok := literal(n, lang, f.Source)
			if !ok {
				return ir.ValueExpr{}
			}
			v.Op, v.Intrinsic, v.Literal = ir.IntrinsicValue, ir.IntrinsicType(lit.Kind), &lit
			return v
		case "predefined_type":
			switch n.Text(f.Source) {
			case "any", "object":
				// An opaque element supplies no members, but it does not erase a written array.
				if !slices.Contains(v.Layers, ir.ArrayLayer) {
					return ir.ValueExpr{}
				}
				v.Intrinsic = ir.Unknown
			case "unknown":
				v.Intrinsic = ir.Unknown
			case "never":
				v.Intrinsic = ir.Never
			case "number", "string", "boolean", "bigint", "symbol":
				v.Intrinsic = ir.IntrinsicType(n.Text(f.Source))
			default:
				return ir.ValueExpr{}
			}
			v.Op = ir.IntrinsicValue
			return v
		case "import_type":
			name := n.ChildByFieldName("qualifier", lang)
			if n.HasError() || name == nil || name.Type(lang) != "type_identifier" {
				return ir.ValueExpr{}
			}
			v.Op, v.Name, v.Input = ir.NamedType, name.Text(f.Source), syntax.NodeSpan(name)
			// Inline imports have no generic_type fact. Keep their arguments
			// at this application, separate from the imported declaration.
			for i := 0; i < n.NamedChildCount(); i++ {
				args := n.NamedChild(i)
				if args.Type(lang) != "type_arguments" {
					continue
				}
				v.Application = syntax.NodeSpan(n)
				r.recordTypeArguments(v.Application, args)
				break
			}
			return v
		case "type_identifier":
			name, at := n.Text(f.Source), syntax.NodeSpan(n)
			kind := standardInstance(name)
			if name == "PromiseRejectedResult" {
				kind = rejectedResult
			}
			if kind != "" && !f.Lexical.TypeParameterAt(name, at) && len(f.Lexical.LookupIn(name, at, ir.TypeSpace)) == 0 {
				v.Op, v.Intrinsic = ir.IntrinsicValue, kind
				return v
			}
			v.Op, v.Name, v.Input = ir.NamedType, name, at
			return v
		case "nested_type_identifier":
			module, name := n.ChildByFieldName("module", lang), n.ChildByFieldName("name", lang)
			if module != nil && module.Type(lang) == "identifier" && name != nil {
				v.Op, v.Name, v.Qualifier, v.Input = ir.NamedType, name.Text(f.Source), module.Text(f.Source), syntax.NodeSpan(n)
			}
			return v
		default:
			return ir.ValueExpr{}
		}
		if n.NamedChildCount() != 1 {
			break
		}
		n = n.NamedChild(0)
	}
	return ir.ValueExpr{}
}

// +spec=Only a bare parameter distributes. Matching singleton tuples
// compare their elements as a whole, even when the input is a union.
// +link=component://docs/languages.md#类型表达式
func (r *typeReader) conditional(n *gts.Node, v *ir.ValueExpr) bool {
	if n.HasError() {
		return false
	}
	var operands []*gts.Node
	for i := 0; i < n.NamedChildCount(); i++ {
		if child := n.NamedChild(i); child.Type(r.lang) != "comment" {
			operands = append(operands, child)
		}
	}
	if len(operands) != 4 {
		return false
	}
	expr := &ir.TypeExpression{Operator: ir.ConditionalType}
	check := operands[0]
	if check.Type(r.lang) == "type_identifier" {
		expr.CheckedParameter, expr.Distributive = r.f.Lexical.Parameter(check.Text(r.f.Source), syntax.NodeSpan(check))
	} else if check.Type(r.lang) == "tuple_type" && operands[1].Type(r.lang) == "tuple_type" &&
		check.NamedChildCount() == 1 && operands[1].NamedChildCount() == 1 {
		operands[0], operands[1] = check.NamedChild(0), operands[1].NamedChild(0)
	}
	v.Op, v.Application, v.Expression = ir.ComputedType, syntax.NodeSpan(n), expr
	slots := make([]ir.ValueExpr, len(operands))
	for i, node := range operands {
		slots[i] = r.valueType(node)
	}
	r.f.Values.TypeArguments[v.Application] = slots
	return true
}

// Lexical declarations take precedence over library types of the same name.
func (r *typeReader) generic(fact *canopy.TypeExpressionFact, v *ir.ValueExpr) *gts.Node {
	if fact == nil {
		return nil
	}
	at := Span{Start: int(fact.NameStartByte), End: int(fact.NameEndByte)}
	text := string(r.f.Source[at.Start:at.End])
	args := fact.Operands
	shadowed := func() bool {
		l := r.f.Lexical
		return l.TypeParameterAt(text, at) || len(l.LookupIn(text, at, ir.TypeSpace)) != 0
	}
	if (text == "Extract" || text == "Exclude") && !shadowed() {
		if len(args) != 2 {
			return nil
		}
		yes, no := ir.InputBranch, ir.NeverBranch
		if text == "Exclude" {
			yes, no = no, yes
		}
		v.Op, v.Application = ir.ComputedType, Span{Start: int(fact.StartByte), End: int(fact.EndByte)}
		v.Expression = &ir.TypeExpression{Operator: ir.ConditionalType, Distributive: true, WhenTrue: yes, WhenFalse: no}
		return nil
	}
	if op, arity := typeOperator(text); op != 0 && !shadowed() {
		if len(args) != arity {
			return nil
		}
		v.Op, v.Expression = ir.ComputedType, &ir.TypeExpression{Operator: op}
		v.Application = Span{Start: int(fact.StartByte), End: int(fact.EndByte)}
		return nil
	}
	switch text {
	case "Record":
		if shadowed() {
			break
		}
		if len(args) == 2 {
			r.recordIndex(fact, v)
		}
		return nil
	case "Readonly", "Partial", "Required":
		if shadowed() {
			break
		}
		if len(args) != 1 {
			return nil
		}
		if v.Presence == ir.DeclaredPresence {
			switch text {
			case "Partial":
				v.Presence = ir.OptionalMembers
			case "Required":
				v.Presence = ir.RequiredMembers
			}
		}
		return r.node(args[0])
	case "PromiseSettledResult", "PromiseFulfilledResult":
		if shadowed() {
			break
		}
		if len(args) != 1 {
			return nil
		}
		ok := ir.ValueExpr{Op: ir.IntrinsicValue, Intrinsic: fulfilledResult, Application: Span{Start: int(fact.StartByte), End: int(fact.EndByte)}}
		if text == "PromiseFulfilledResult" {
			v.Op, v.Intrinsic, v.Application = ok.Op, ok.Intrinsic, ok.Application
			return nil
		}
		v.Op = ir.CompoundType
		v.Compound = &ir.Composition[ir.ValueExpr]{Kind: ir.Union, Parts: []ir.ValueExpr{ok, {Op: ir.IntrinsicValue, Intrinsic: rejectedResult}}}
		return nil
	case "Map", "ReadonlyMap", "Set", "ReadonlySet":
		if shadowed() {
			break
		}
		kind := standard().library.Applications[text]
		if len(args) != len(standard().library.Types[kind].Constructor) {
			return nil
		}
		v.Op, v.Intrinsic, v.Application = ir.IntrinsicValue, kind, Span{Start: int(fact.StartByte), End: int(fact.EndByte)}
		return nil
	case "InstanceType":
		if shadowed() {
			break
		}
		if len(args) != 1 {
			return nil
		}
		query := r.node(args[0])
		if query == nil || query.Type(r.lang) != "type_query" || query.NamedChildCount() != 1 {
			return nil
		}
		name := query.NamedChild(0)
		if name.Type(r.lang) != "identifier" {
			return nil
		}
		v.Op, v.Input = ir.InstanceType, syntax.NodeSpan(name)
		r.f.Values.Values[v.Input] = ir.ValueExpr{Op: ir.ValueName, Name: name.Text(r.f.Source)}
		return nil
	case "Iterable", "IterableIterator", "Generator", "IteratorObject",
		"AsyncIterable", "AsyncIterableIterator", "AsyncGenerator", "AsyncIteratorObject":
		if shadowed() {
			break
		}
		// The return and next slots do not contribute to a loop binding.
		if len(args) < 1 || len(args) > 3 || v.Presence != ir.DeclaredPresence {
			return nil
		}
		layer := ir.IterableLayer
		if strings.HasPrefix(text, "Async") {
			layer = ir.AsyncIterableLayer
		}
		v.Layers = append(v.Layers, layer)
		return r.node(args[0])
	case "Array", "ReadonlyArray", "Promise", "PromiseLike", "ArrayIterator", "MapIterator":
		if shadowed() {
			break
		}
		if len(args) != 1 || v.Presence != ir.DeclaredPresence {
			return nil
		}
		layer := ir.IterableLayer
		switch text {
		case "Array", "ReadonlyArray":
			layer = ir.ArrayLayer
		case "Promise", "PromiseLike":
			layer = ir.PromiseLayer
		}
		v.Layers = append(v.Layers, layer)
		return r.node(args[0])
	}

	v.Application = Span{Start: int(fact.StartByte), End: int(fact.EndByte)}
	return syntax.NodeAtExactRange(r.root, fact.NameStartByte, fact.NameEndByte)
}

// Heritage clauses and inline imports spell their arguments outside
// generic_type. Each application owns the same ordered slot representation.
func (r *typeReader) recordTypeArguments(at Span, args *gts.Node) {
	flow := r.f.Values
	if _, ok := flow.TypeArguments[at]; ok {
		return
	}
	var slots []ir.ValueExpr
	for i := 0; i < args.NamedChildCount(); i++ {
		if arg := args.NamedChild(i); arg.Type(r.lang) != "comment" {
			slots = append(slots, r.valueType(arg))
		}
	}
	flow.TypeArguments[at] = slots
}

// Canopy does not expose the slots of tuple_type. Detach each fixed
// position, including unsupported types, before the syntax tree is released.
func (r *typeReader) recordTuple(n *gts.Node) {
	if n.HasError() {
		return
	}
	slots := make([]ir.ValueExpr, 0, n.NamedChildCount())
	for i := 0; i < n.NamedChildCount(); i++ {
		item := n.NamedChild(i)
		switch item.Type(r.lang) {
		case "comment":
			continue
		case "rest_type":
			return
		case "required_parameter", "optional_parameter":
			if pattern := item.ChildByFieldName("pattern", r.lang); pattern != nil && pattern.Type(r.lang) == "rest_pattern" {
				return
			}
			item = item.ChildByFieldName("type", r.lang)
		case "optional_type":
			item = item.NamedChild(0)
		}
		slots = append(slots, r.valueType(item))
	}
	r.f.Values.TypeArguments[syntax.NodeSpan(n)] = slots
}

func typeOperator(name string) (ir.TypeOperator, int) {
	switch name {
	case "Pick":
		return ir.PickType, 2
	case "Omit":
		return ir.OmitType, 2
	case "Parameters":
		return ir.ParameterTypes, 1
	case "ReturnType":
		return ir.ReturnType, 1
	case "Awaited":
		return ir.AwaitedType, 1
	case "NonNullable":
		return ir.NonNullableType, 1
	}
	return 0, 0
}

// +spec=Only a namespace consumes its first member during import binding.
// Lower subsequent selections to the same type operations as T["member"].
// +link=component://docs/analysis.md#类型求值
func (r *typeReader) typeQuery(n *gts.Node, query ir.ValueExpr) ir.ValueExpr {
	f := r.f
	slot := &query
	for n != nil && n.Type(r.lang) == "member_expression" {
		// In nested queries gotreesitter can return an inner property by
		// field name. Use direct children until field lookup is local.
		if n.NamedChildCount() < 2 {
			return ir.ValueExpr{}
		}
		base, property := n.NamedChild(0), n.NamedChild(n.NamedChildCount()-1)
		if property.Type(r.lang) != "property_identifier" {
			return ir.ValueExpr{}
		}
		name := property.Text(f.Source)
		if base.Type(r.lang) == "identifier" {
			root := base.Text(f.Source)
			if site, ok := f.Lexical.ImportAt(root, syntax.NodeSpan(base), ir.ValueSpace); ok && f.Imports[site.Import].Bindings[site.Binding].Namespace {
				slot.Op, slot.Input, slot.Name, slot.Qualifier = ir.TypeQuery, syntax.NodeSpan(n), name, root
				return query
			}
		}
		slot.Op, slot.Application = ir.ComputedType, syntax.NodeSpan(n)
		slot.Expression = &ir.TypeExpression{Operator: ir.MemberType, Member: name}
		operand := make([]ir.ValueExpr, 1)
		f.Values.TypeArguments[slot.Application] = operand
		slot = &operand[0]
		n = base
	}
	if n == nil || n.Type(r.lang) != "identifier" {
		return ir.ValueExpr{}
	}
	slot.Op, slot.Input, slot.Name = ir.TypeQuery, syntax.NodeSpan(n), n.Text(f.Source)
	return query
}

// Canopy exposes the enclosing annotation but not lookup_type operands.
// Read the two direct children until it supplies these detached ranges.
func indexedType(n *gts.Node, lang *gts.Language, src []byte) (*gts.Node, *ir.TypeExpression) {
	if n.HasError() {
		return nil, nil
	}
	var base, index *gts.Node
	for i := 0; i < n.NamedChildCount(); i++ {
		child := n.NamedChild(i)
		if child.Type(lang) == "comment" {
			continue
		}
		if base == nil {
			base = child
		} else if index == nil {
			index = child
		} else {
			return nil, nil
		}
	}
	if index == nil {
		return nil, nil
	}
	if index.Type(lang) == "predefined_type" {
		switch index.Text(src) {
		case "number":
			return base, &ir.TypeExpression{Operator: ir.NumericIndexType}
		case "string":
			return base, &ir.TypeExpression{Operator: ir.StringIndexType}
		}
	}
	if index.Type(lang) != "literal_type" || index.NamedChildCount() != 1 {
		return nil, nil
	}
	literal := index.NamedChild(0)
	text := literal.Text(src)
	switch literal.Type(lang) {
	case "number":
		if pos, err := strconv.Atoi(text); err == nil && pos >= 0 {
			return base, &ir.TypeExpression{Operator: ir.PositionType, Index: pos}
		}
	case "string":
		if len(text) > 2 && !strings.Contains(text, "\\") {
			return base, &ir.TypeExpression{Operator: ir.MemberType, Member: text[1 : len(text)-1]}
		}
	}
	return nil, nil
}
