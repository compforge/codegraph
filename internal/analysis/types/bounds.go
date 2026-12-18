package types

import "github.com/compforge/codegraph/internal/ir"

// +spec=Use the bound only for an operation that needs a receiver. Never
// replace a type parameter in a signature, result or type argument.
// +why=The solver resolves each bound in its own lexical scope. An unseeded
// cycle stays unknown. A named application keeps its arguments lazy.
// +link=component://docs/analysis.md#泛型上界与成员查找
func ApparentType(t ir.Type, read func(ir.ExpressionKey) (ir.TypeSet, bool), charge func(int) error) (ir.Type, error) {
	if len(t.Layers) != 0 {
		return t, nil
	}
	if t.Parameter.Owner.Path != "" {
		if err := charge(1); err != nil {
			return ir.Type{}, err
		}
		bound, declared := read(t.Parameter.BoundKey())
		if !declared {
			// An unbounded T contributes no members of its own. Other
			// constituents of T & A can still supply members.
			return t, nil
		}
		if len(bound) != 1 {
			return ir.Type{}, nil
		}
		return Wrap(bound[0], ir.ValueExpr{MemberRules: t.MemberRules}, t.Confidence.Weaker(ir.Constrained)), nil
	}
	if t.Compound == nil {
		return t, nil
	}
	var parts []ir.Type
	for i, part := range t.Compound.Parts {
		if part.Parameter.Owner.Path == "" && part.Compound == nil {
			continue
		}
		if parts == nil {
			if err := charge(len(t.Compound.Parts)); err != nil {
				return ir.Type{}, err
			}
			parts = append([]ir.Type(nil), t.Compound.Parts...)
		}
		next, err := ApparentType(part, read, charge)
		if err != nil || !next.Known() {
			return ir.Type{}, err
		}
		parts[i] = next
	}
	if parts == nil {
		return t, nil
	}
	return Wrap(Compose(t.Compound.Kind, parts), ir.ValueExpr{MemberRules: t.MemberRules}, t.Confidence), nil
}
