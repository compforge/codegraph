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
	selector = r.unparenthesize(selector)
	if input := r.typeofOperand(selector); input != nil {
		if tag := r.receiverTest(input, ir.Predicate{Kind: ir.RuntimeCheck}, false); tag != nil {
			s.Tag = &tag.Guard
		}
	} else if selector.Type(r.lang) == "member_expression" {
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
				if s.Tag != nil && s.Tag.Kind == ir.RuntimeCheck {
					arm.Kinds = runtimeKinds(value)
					if arm.Kinds == 0 {
						s.Tag = nil
					}
				}
			} else {
				if !r.namedConstant(label) || s.Tag != nil && s.Tag.Kind != ir.LiteralMatch {
					s.Tag = nil
				}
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
