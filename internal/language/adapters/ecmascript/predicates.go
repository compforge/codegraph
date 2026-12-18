package ecmascript

import (
	"strconv"
	"strings"

	gts "github.com/odvcencio/gotreesitter"
	canopy "m31labs.dev/canopy/pkg/facts"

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

func hasBase(decl *gts.Node, lang *gts.Language) bool {
	for i := 0; i < decl.NamedChildCount(); i++ {
		if decl.NamedChild(i).Type(lang) == "extends_type_clause" {
			return true
		}
	}
	return false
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

// Preserve the domain separately from optionality. A use can require
// a normally optional tag without changing the shared declaration.
func (r *typeReader) recordLiterals(n *gts.Node) {
	name, ann := n.ChildByFieldName("name", r.lang), n.ChildByFieldName("type", r.lang)
	if name == nil || ann == nil {
		return
	}
	r.recordDomain(syntax.NodeSpan(name), r.expressions[syntax.NodeSpan(ann)], optionalMember(n, r.lang))
}

func (r *typeReader) recordDomain(site Span, fact *canopy.TypeExpressionFact, optional bool) {
	if fact == nil || fact.Incomplete {
		return
	}
	domain := ir.LiteralDomain{Optional: optional}
	parts := r.alternatives(fact.Operands...)
	for _, op := range parts {
		if len(parts) == 1 && (op.NodeType == "type_identifier" || op.NodeType == "nested_type_identifier") {
			alias := r.valueType(r.node(op))
			if alias.Op != ir.NamedType {
				return
			}
			domain.Alias = &alias
			break
		}
		if op.NodeType != "literal_type" {
			return
		}
		if op.StringValue != nil {
			domain.Values = append(domain.Values, ir.Literal{Kind: "string", Value: *op.StringValue})
			continue
		}
		node := r.node(op)
		if node != nil && node.Type(r.lang) == "literal_type" && node.NamedChildCount() == 1 {
			node = node.NamedChild(0)
		}
		value, ok := literal(node, r.lang, r.f.Source)
		if !ok {
			return
		}
		domain.Values = append(domain.Values, value)
	}
	if len(parts) == 0 {
		return
	}
	if r.f.Values.LiteralDomains == nil {
		r.f.Values.LiteralDomains = map[Span]ir.LiteralDomain{}
	}
	r.f.Values.LiteralDomains[site] = domain
}

func (r flowReader) discriminant(access, value *gts.Node, exclude bool) *branchTest {
	if access == nil || access.Type(r.lang) != "member_expression" {
		return nil
	}
	tag, ok := literal(value, r.lang, r.file.Source)
	if !ok {
		return nil
	}
	return r.memberTest(access, ir.Predicate{Kind: ir.LiteralMatch, Values: ir.LiteralSet{tag: {}}}, exclude)
}

func (r flowReader) memberTest(access *gts.Node, p ir.Predicate, negate bool) *branchTest {
	selector := access.ChildByFieldName("property", r.lang)
	if selector == nil || selector.Type(r.lang) != "property_identifier" {
		return nil
	}
	p.Member = selector.Text(r.file.Source)
	return r.receiverTest(access.ChildByFieldName("object", r.lang), p, negate)
}

func (r flowReader) receiverTest(receiver *gts.Node, p ir.Predicate, negate bool) *branchTest {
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
	return &branchTest{guard: ir.Guard{Variable: v, Predicate: p}, negate: negate}
}

func (r flowReader) memberWrite(n *gts.Node, out *[]flowAction) {
	for n != nil && (n.Type(r.lang) == "member_expression" || n.Type(r.lang) == "subscript_expression") {
		n = n.ChildByFieldName("object", r.lang)
	}
	if variable, ok := r.variable(n); ok {
		*out = append(*out, flowAction{kind: writeMember, variable: variable, site: syntax.NodeSpan(n)})
	}
}
