package ecmascript

import (
	gts "github.com/odvcencio/gotreesitter"

	"github.com/compforge/codegraph/internal/frontend/syntax"
	"github.com/compforge/codegraph/internal/ir"
)

// +spec=Evaluate the selector once. Computed case expressions can mutate
// its source. Keep their effects separate from those of each body.
// +link=component://docs/languages.md#联合类型的条件收窄
func (r flowReader) selection(n *gts.Node, out *[]ir.FlowAction) {
	selector, body := n.ChildByFieldName("value", r.lang), n.ChildByFieldName("body", r.lang)
	if selector == nil || body == nil || n.HasError() {
		*out = append(*out, ir.FlowInvalidation{Barrier: ir.InvalidateAll, MayJump: true})
		return
	}
	r.walk(selector, out)
	s := &ir.FlowSwitch{Site: syntax.NodeSpan(selector)}
	for selector.Type(r.lang) == "parenthesized_expression" && selector.NamedChildCount() == 1 {
		selector = selector.NamedChild(0)
	}
	if selector.Type(r.lang) == "member_expression" {
		if tag := r.memberTest(selector, ir.Predicate{Kind: ir.LiteralMatch}, false); tag != nil {
			s.Tag = &tag.Guard
		}
	}
	for i := 0; i < body.NamedChildCount(); i++ {
		clause := body.NamedChild(i)
		arm := ir.SwitchCase{Fallthrough: true}
		switch clause.Type(r.lang) {
		case "comment":
			continue
		case "switch_default":
			arm.Default = true
		case "switch_case":
			label := clause.ChildByFieldName("value", r.lang)
			arm.Site = syntax.NodeSpan(label)
			value, ok := literal(label, r.lang, r.file.Source)
			if ok {
				arm.Value = value
			} else {
				r.walk(label, &arm.Evaluate)
			}
		default:
			*out = append(*out, ir.FlowInvalidation{Barrier: ir.InvalidateAll, MayJump: true})
			return
		}
		for j := 0; j < clause.NamedChildCount(); j++ {
			stmt := clause.NamedChild(j)
			if !arm.Default && syntax.NodeSpan(stmt) == arm.Site {
				continue
			}
			r.walk(stmt, &arm.Body)
		}
		s.Cases = append(s.Cases, arm)
	}
	*out = append(*out, s)
}
