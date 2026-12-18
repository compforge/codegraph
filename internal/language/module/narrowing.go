package module

import (
	"github.com/compforge/codegraph/internal/analysis/types"
	"github.com/compforge/codegraph/internal/ir"
)

// +spec=Apply predicates only to the tested lexical root and receiver path.
// +link=component://docs/analysis.md#控制流与类型收窄
func (v *valueResolver) narrow(site ir.ExpressionKey, t ir.Type) (ir.Type, error) {
	flow := v.files[site.Path].Values
	if flow == nil {
		return t, nil
	}
	root, path := flow.AccessPath(site.Span)
	conditions := v.graph.Conditions[site.Path][root]
	rule := types.Refinement{Values: &v.graph.Values, Domain: v.memberDomain, Properties: v.properties}
	return rule.Apply(t, path, conditions)
}

func (v *valueResolver) shapeSite(t ir.Type) ir.ExpressionKey {
	key := t.Structural
	if ref := t.Symbol.Anchor; ref.IsDeclaration() {
		key.Path = ref.Path
		key.Span = v.files[ref.Path].Declarations[ref.Declaration].NameSpan
	}
	return key
}

func (v *valueResolver) properties(t ir.Type) map[string]bool {
	key := v.shapeSite(t)
	if flow := v.files[key.Path].Values; flow != nil {
		return flow.Properties[key.Span]
	}
	return nil
}

func (v *valueResolver) memberDomain(t ir.Type, member string) ([]ir.Literal, error) {
	if site := t.Structural; site.Path != "" {
		flow := v.files[site.Path].Values
		if obj, ok := flow.Literals[site.Span]; ok {
			field := obj.Fields[member]
			if field.AfterSpreads == len(obj.Spreads) {
				if lit := flow.Values[field.Value].Literal; lit != nil {
					return []ir.Literal{*lit}, nil
				}
			}
			return nil, nil
		}
	}
	matches, err := v.lookupMembers(t, member)
	if err != nil || len(matches) != 1 {
		return nil, err
	}
	return v.literalDomain(matches[0].Ref, t.Presence)
}

// Only an unambiguous chain of type aliases can prove a closed domain.
func (v *valueResolver) literalDomain(ref ir.Ref, presence ir.PresenceMode) ([]ir.Literal, error) {
	seen := map[ir.Ref]bool{}
	for !seen[ref] {
		f := v.files[ref.Path]
		if f.Values == nil {
			return nil, nil
		}
		domain := f.Values.LiteralDomains[f.Declarations[ref.Declaration].NameSpan]
		if domain.Optional && presence != ir.RequiredMembers {
			return nil, nil
		}
		if domain.Alias == nil {
			return domain.Values, nil
		}
		seen[ref] = true
		if err := v.graph.Values.Charge(1); err != nil {
			return nil, err
		}
		a := domain.Alias
		if a.Qualifier == "" && f.Lexical.TypeParameterAt(a.Name, a.Input) {
			return nil, nil
		}
		binding, err := v.resolveName(f, a.Name, a.Qualifier, a.Input, typeDeclarations)
		if err != nil || len(binding.Targets) != 1 {
			return nil, err
		}
		ref = binding.Targets[0].Ref
		if !ref.IsDeclaration() || v.files[ref.Path].Declarations[ref.Declaration].Kind != "type_alias" {
			return nil, nil
		}
	}
	return nil, nil
}
