package ecmascript

import (
	"strconv"
	"strings"

	gts "github.com/odvcencio/gotreesitter"

	"github.com/compforge/codegraph/internal/frontend/syntax"
	"github.com/compforge/codegraph/internal/ir"
)

// Match only values whose runtime equality follows from the written token.
func literal(n *gts.Node, lang *gts.Language, src []byte) (ir.Literal, bool) {
	if n == nil || n.HasError() || n.IsMissing() {
		return ir.Literal{}, false
	}
	kind, text := n.Type(lang), n.Text(src)
	switch kind {
	case "string":
		if len(text) < 2 || strings.Contains(text, "\\") {
			return ir.Literal{}, false
		}
		text = text[1 : len(text)-1]
	case "true", "false":
		kind = "boolean"
	case "number":
		if _, err := strconv.ParseUint(text, 10, 53); err != nil || len(text) > 1 && text[0] == '0' {
			return ir.Literal{}, false
		}
	default:
		return ir.Literal{}, false
	}
	return ir.Literal{Kind: kind, Value: text}, true
}

func interfaceBases(decl *gts.Node, lang *gts.Language) []Span {
	for i := 0; i < decl.NamedChildCount(); i++ {
		clause := decl.NamedChild(i)
		if clause.Type(lang) != "extends_type_clause" {
			continue
		}
		var bases []Span
		for j := 0; j < clause.NamedChildCount(); j++ {
			if base := clause.NamedChild(j); base.Type(lang) != "comment" {
				bases = append(bases, syntax.NodeSpan(base))
			}
		}
		return bases
	}
	return nil
}

// +spec=Absence is evidence only for a fully understood property list.
// +why=An index signature, computed key or unresolved base can supply other names.
// +link=component://docs/languages.md
func (r *typeReader) recordProperties(site, body *gts.Node) {
	if site == nil || body == nil || body.HasError() {
		return
	}
	props := map[string]bool{}
	for i := 0; i < body.NamedChildCount(); i++ {
		m := body.NamedChild(i)
		switch m.Type(r.lang) {
		case "comment":
			continue
		case "property_signature", "method_signature":
		default:
			return
		}
		name := m.ChildByFieldName("name", r.lang)
		if name == nil || name.Type(r.lang) != "property_identifier" {
			return
		}
		props[name.Text(r.f.Source)] = !optionalMember(m, r.lang)
	}
	r.f.Values.Properties[syntax.NodeSpan(site)] = props
}

func optionalMember(n *gts.Node, lang *gts.Language) bool {
	for i := 0; i < n.ChildCount(); i++ {
		if n.Child(i).Type(lang) == "?" {
			return true
		}
	}
	return false
}

// +spec=Loose nullish equality accepts both empty values. Strict equality
// distinguishes them. A lexical binding named undefined is a normal operand.
// +link=component://docs/languages.md#联合类型的条件收窄
func (r flowReader) equalityTest(left, right *gts.Node, operator string) *ir.BranchTest {
	left, right = r.unparenthesize(left), r.unparenthesize(right)
	if _, ok := literal(left, r.lang, r.file.Source); ok {
		left, right = right, left
	}
	if input := r.typeofOperand(left); input != nil {
		label, ok := literal(right, r.lang, r.file.Source)
		kinds := runtimeKinds(label)
		if !ok || kinds == 0 {
			return nil
		}
		return r.receiverTest(input, ir.Predicate{Kind: ir.RuntimeCheck, Kinds: kinds}, operator == "!==" || operator == "!=")
	}
	if nullish(r.file, r.lang, left) {
		left, right = right, left
	}
	if nullish(r.file, r.lang, right) {
		mask := ir.Nullish
		if operator == "===" || operator == "!==" {
			mask = ir.MayBeUndefined
			if right.Type(r.lang) == "null" {
				mask = ir.MayBeNull
			}
		}
		return r.receiverTest(left, ir.Predicate{Kind: ir.RuntimeCheck, Kinds: mask}, operator == "!==" || operator == "!=")
	}
	if operator == "==" || operator == "!=" {
		return nil
	}
	if left != nil && left.Type(r.lang) == "identifier" {
		if tag, ok := literal(right, r.lang, r.file.Source); ok {
			return r.receiverTest(left, ir.Predicate{Kind: ir.LiteralMatch, Values: ir.LiteralSet{tag: {}}}, operator == "!==")
		}
	}
	if right != nil && right.Type(r.lang) == "member_expression" && (left == nil || left.Type(r.lang) != "member_expression") {
		left, right = right, left
	}
	return r.discriminant(left, right, operator == "!==")
}

func (r flowReader) typeofOperand(n *gts.Node) *gts.Node {
	if n == nil || n.Type(r.lang) != "unary_expression" {
		return nil
	}
	if op := n.ChildByFieldName("operator", r.lang); op == nil || op.Text(r.file.Source) != "typeof" {
		return nil
	}
	return r.unparenthesize(n.ChildByFieldName("argument", r.lang))
}

// +spec=ECMAScript typeof includes null and arrays in "object". Only
// the adapter translates these spellings to shared runtime categories.
// +link=component://docs/languages.md#联合类型的条件收窄
func runtimeKinds(label ir.Literal) ir.RuntimeKinds {
	if label.Kind != "string" {
		return 0
	}
	switch label.Value {
	case "number":
		return ir.MayBeNumber
	case "string":
		return ir.MayBeString
	case "boolean":
		return ir.MayBeBoolean
	case "bigint":
		return ir.MayBeBigInt
	case "symbol":
		return ir.MayBeSymbol
	case "function":
		return ir.MayBeFunction
	case "undefined":
		return ir.MayBeUndefined
	case "object":
		return ir.MayBeObject | ir.MayBeNull | ir.MayBeArray
	}
	return 0
}

func (r flowReader) unparenthesize(n *gts.Node) *gts.Node {
	for n != nil && n.Type(r.lang) == "parenthesized_expression" && n.NamedChildCount() == 1 {
		n = n.NamedChild(0)
	}
	return n
}

func (r flowReader) discriminant(access, value *gts.Node, exclude bool) *ir.BranchTest {
	if access == nil || access.Type(r.lang) != "member_expression" {
		return nil
	}
	test := r.memberTest(access, ir.Predicate{Kind: ir.LiteralMatch}, exclude)
	if test == nil || !r.setTag(&test.Guard, value) {
		return nil
	}
	return test
}

func (r flowReader) setTag(guard *ir.Guard, value *gts.Node) bool {
	if tag, ok := literal(value, r.lang, r.file.Source); ok {
		guard.Values = ir.LiteralSet{tag: {}}
		return true
	}
	if !r.namedConstant(value) {
		return false
	}
	guard.Operand = syntax.NodeSpan(value)
	return true
}

func (r flowReader) namedConstant(n *gts.Node) bool {
	if n == nil || n.Type(r.lang) != "member_expression" || n.ChildByFieldName("optional_chain", r.lang) != nil {
		return false
	}
	obj, key := n.ChildByFieldName("object", r.lang), n.ChildByFieldName("property", r.lang)
	return obj != nil && obj.Type(r.lang) == "identifier" && key != nil && key.Type(r.lang) == "property_identifier"
}

func (r flowReader) memberTest(access *gts.Node, p ir.Predicate, negate bool) *ir.BranchTest {
	selector := access.ChildByFieldName("property", r.lang)
	if selector == nil || selector.Type(r.lang) != "property_identifier" {
		return nil
	}
	p.Member = selector.Text(r.file.Source)
	return r.receiverTest(access.ChildByFieldName("object", r.lang), p, negate)
}

// Optional calls can use the anonymous ?. token instead of a named field.
func (r flowReader) optionalCall(n *gts.Node) bool {
	for i := 0; i < n.ChildCount(); i++ {
		switch n.Child(i).Type(r.lang) {
		case "?.", "optional_chain":
			return true
		}
	}
	return false
}

// +spec=Only the unshadowed built-in can establish array shape. The
// element type remains independent of the runtime check.
// +link=component://docs/analysis.md#部分类型信息
func (r flowReader) callTest(n *gts.Node) *ir.BranchTest {
	flow := r.file.Values
	site := syntax.NodeSpan(n)
	call := flow.Values[site]
	// The declaring module chooses the tested argument after callable binding.
	if call.Op == ir.CallResult && call.Name != "" && !call.Spread && len(flow.Arguments[site]) > 0 && !r.optionalCall(n) {
		return &ir.BranchTest{Guard: ir.Guard{Operand: site, Predicate: ir.Predicate{Kind: ir.TypeTest}}}
	}
	if call.Op != ir.MethodResult || call.Name != "isArray" || call.Spread || len(flow.Arguments[site]) != 1 {
		return nil
	}
	base := flow.Values[call.Input]
	if base.Intrinsic != arrayConstructor {
		return nil
	}
	at := flow.Arguments[site][0]
	value := syntax.NodeAtExactRange(n, uint32(at.Start), uint32(at.End))
	return r.receiverTest(value, ir.Predicate{Kind: ir.RuntimeCheck, Kinds: ir.MayBeArray}, false)
}

func (r flowReader) receiverTest(receiver *gts.Node, p ir.Predicate, negate bool) *ir.BranchTest {
	if receiver == nil {
		return nil
	}
	root := receiver
	if receiver.Type(r.lang) != "identifier" {
		site, path := r.file.Values.AccessPath(syntax.NodeSpan(receiver))
		if site.End == 0 {
			return nil
		}
		root = syntax.NodeAtExactRange(receiver, uint32(site.Start), uint32(site.End))
		p.Path = path
	}
	v, ok := r.variable(root)
	if !ok {
		return nil
	}
	return &ir.BranchTest{Guard: ir.Guard{Variable: v, Predicate: p}, Negate: negate}
}

func (r flowReader) writtenMember(access *gts.Node) string {
	if key := access.ChildByFieldName("property", r.lang); key != nil {
		switch key.Type(r.lang) {
		case "property_identifier", "private_property_identifier":
			return key.Text(r.file.Source)
		}
	}
	if index, ok := literal(access.ChildByFieldName("index", r.lang), r.lang, r.file.Source); ok && index.Kind == "string" {
		return index.Value
	}
	return ""
}

func (r flowReader) memberWrite(n, right *gts.Node, out *[]ir.FlowAction) {
	if n == nil {
		return
	}
	access := n
	if obj := access.ChildByFieldName("object", r.lang); r.fieldWrites != nil && obj != nil && obj.Type(r.lang) == "this" {
		values := r.file.Values
		owner := values.Values[syntax.NodeSpan(obj)].Input
		class := values.Receivers[owner].Class
		if class.End != 0 {
			if r.fieldWrites[class] == nil {
				r.fieldWrites[class] = map[string]bool{}
			}
			r.fieldWrites[class][r.writtenMember(access)] = true
		}
		return
	}
	for n != nil && (n.Type(r.lang) == "member_expression" || n.Type(r.lang) == "subscript_expression") {
		n = n.ChildByFieldName("object", r.lang)
	}
	if variable, ok := r.variable(n); ok {
		site := syntax.NodeSpan(access)
		*out = append(*out, ir.FlowAccess{Kind: ir.StoreMember, Variable: variable, Span: site})
		if access.ChildByFieldName("object", r.lang) != n {
			return
		}
		name := r.writtenMember(access)
		flow := r.file.Values
		if flow.MemberWrites == nil {
			flow.MemberWrites = map[Span]ir.MemberWrite{}
		}
		flow.MemberWrites[site] = ir.MemberWrite{Receiver: syntax.NodeSpan(n), Name: name, Captured: r.captured(variable)}
		if right != nil && name != "" {
			r.recordWrite(site, right)
		}
	}
}
