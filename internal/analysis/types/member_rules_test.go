package types

import (
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=Two uses of one declaration can disagree on optionality. The
// outer use takes precedence without changing a previous specialization.
// +link=component://docs/analysis.md#成员可选性
func TestMemberRules(t *testing.T) {
	base := ir.Type{Symbol: ir.SymbolID{Anchor: ir.DeclarationRef("model", 0)}, Confidence: ir.Exact}
	makeOptional := ir.ValueExpr{MemberRules: ir.MemberRules{Presence: ir.OptionalMembers}}
	makeRequired := ir.ValueExpr{MemberRules: ir.MemberRules{Presence: ir.RequiredMembers}}
	optional := Wrap(base, makeOptional, ir.Constrained)
	required := Wrap(optional, makeRequired, ir.Constrained)
	if optional.SameType(required) || base.SameType(required) || !optional.SameType(Wrap(required, makeOptional, ir.Constrained)) {
		t.Fatal(base, optional, required)
	}
	if base.Presence != ir.DeclaredPresence || optional.Presence.Required(true) || !required.Presence.Required(false) {
		t.Fatal("member presence was not scoped to the application")
	}
}
