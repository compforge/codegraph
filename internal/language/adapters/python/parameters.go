package python

import (
	gts "github.com/odvcencio/gotreesitter"
	canopy "m31labs.dev/canopy/pkg/facts"

	"github.com/compforge/codegraph/internal/frontend/syntax"
	"github.com/compforge/codegraph/internal/ir"
)

func pythonLambdaParameterName(parameter *gts.Node, lang *gts.Language) *gts.Node {
	n := parameter
	switch n.Type(lang) {
	case "typed_parameter":
		n = n.NamedChild(0)
	case "default_parameter", "typed_default_parameter":
		n = n.ChildByFieldName("name", lang)
	}
	if n == nil {
		return nil
	}
	if n.Type(lang) == "list_splat_pattern" || n.Type(lang) == "dictionary_splat_pattern" {
		n = n.NamedChild(0)
	}
	if n != nil && n.Type(lang) == "identifier" {
		return n
	}
	return nil
}

func visitPythonParameterExpressions(parameter *gts.Node, lang *gts.Language, visit func(*gts.Node)) {
	for _, field := range []string{"type", "value"} {
		if expr := parameter.ChildByFieldName(field, lang); expr != nil {
			visit(expr)
		}
	}
}

func nodeContains(outer, inner *gts.Node) bool {
	return outer != nil && outer.StartByte() <= inner.StartByte() && outer.EndByte() >= inner.EndByte()
}

// A signature supplies the annotation range. Only a bare class name or one
// namespace qualifier supplies receiver identity; a union or expression does not.
func parameterReceiver(p canopy.ParameterFact, owner *gts.Node, lang *gts.Language, source []byte) (ir.CallTarget, bool) {
	n := syntax.NodeAtExactRange(owner, p.TypeStartByte, p.TypeEndByte)
	if n != nil && n.Type(lang) == "type" && n.NamedChildCount() == 1 {
		n = n.NamedChild(0)
	}
	if n == nil {
		return ir.CallTarget{}, false
	}
	hint := ir.CallTarget{Kind: "method", Basis: "receiver_binding", Annotation: syntax.NodeSpan(n)}
	switch n.Type(lang) {
	case "identifier":
		hint.ReceiverType = p.Type
	case "attribute":
		base, member := n.ChildByFieldName("object", lang), n.ChildByFieldName("attribute", lang)
		if base == nil || base.Type(lang) != "identifier" || member == nil {
			return ir.CallTarget{}, false
		}
		hint.Module, hint.ReceiverType = base.Text(source), member.Text(source)
	default:
		return ir.CallTarget{}, false
	}
	return hint, true
}
