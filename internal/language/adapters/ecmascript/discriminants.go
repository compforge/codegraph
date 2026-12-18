package ecmascript

import (
	"strconv"
	"strings"

	"github.com/compforge/codegraph/internal/language/syntax"
	"github.com/compforge/codegraph/internal/semantic"
	gts "github.com/odvcencio/gotreesitter"
	canopy "m31labs.dev/canopy/pkg/facts"
)

// Match only values whose runtime equality follows from the written token.
func literal(n *gts.Node, lang *gts.Language, src []byte) (semantic.Literal, bool) {
	if n == nil || n.HasError() || n.IsMissing() {
		return semantic.Literal{}, false
	}
	kind, text := n.Type(lang), n.Text(src)
	switch kind {
	case "string":
		if len(text) < 2 || strings.Contains(text, "\\") {
			return semantic.Literal{}, false
		}
		text = text[1 : len(text)-1]
	case "true", "false":
		kind = "boolean"
	case "number":
		if _, err := strconv.ParseUint(text, 10, 53); err != nil || len(text) > 1 && text[0] == '0' {
			return semantic.Literal{}, false
		}
	default:
		return semantic.Literal{}, false
	}
	return semantic.Literal{Kind: kind, Value: text}, true
}

// Optional or open-ended tags cannot exclude a constituent. Preserve only
// complete literal domains, including unions of multiple literal values.
func (r *typeReader) recordLiterals(n *gts.Node) {
	name, ann := n.ChildByFieldName("name", r.lang), n.ChildByFieldName("type", r.lang)
	if name == nil || ann == nil {
		return
	}
	for i := 0; i < n.ChildCount(); i++ {
		if n.Child(i).Type(r.lang) == "?" {
			return
		}
	}
	r.recordDomain(syntax.NodeSpan(name), r.expressions[syntax.NodeSpan(ann)])
}

func (r *typeReader) recordDomain(site Span, fact *canopy.TypeExpressionFact) {
	if fact == nil || fact.Incomplete {
		return
	}
	var domain semantic.LiteralDomain
	parts := r.alternatives(fact.Operands...)
	for _, op := range parts {
		if len(parts) == 1 && (op.NodeType == "type_identifier" || op.NodeType == "nested_type_identifier") {
			alias := r.valueType(r.node(op))
			if alias.Op != semantic.NamedType {
				return
			}
			domain.Alias = &alias
			break
		}
		if op.NodeType != "literal_type" {
			return
		}
		if op.StringValue != nil {
			domain.Values = append(domain.Values, semantic.Literal{Kind: "string", Value: *op.StringValue})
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
		r.f.Values.LiteralDomains = map[Span]semantic.LiteralDomain{}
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
	selector := access.ChildByFieldName("property", r.lang)
	receiver := access.ChildByFieldName("object", r.lang)
	if receiver == nil || selector == nil || selector.Type(r.lang) != "property_identifier" {
		return nil
	}
	root, path := r.file.Values.AccessPath(syntax.NodeSpan(receiver))
	if root.End == 0 {
		return nil
	}
	v, ok := r.variable(syntax.NodeAtExactRange(access, uint32(root.Start), uint32(root.End)))
	if !ok {
		return nil
	}
	test := semantic.Discriminant{Path: path, Member: selector.Text(r.file.Source), Value: tag, Exclude: exclude}
	return &branchTest{variable: v, discriminant: test}
}

func (r flowReader) memberWrite(n *gts.Node, out *[]flowAction) {
	for n != nil && (n.Type(r.lang) == "member_expression" || n.Type(r.lang) == "subscript_expression") {
		n = n.ChildByFieldName("object", r.lang)
	}
	if variable, ok := r.variable(n); ok {
		*out = append(*out, flowAction{kind: writeMember, variable: variable, site: syntax.NodeSpan(n)})
	}
}
