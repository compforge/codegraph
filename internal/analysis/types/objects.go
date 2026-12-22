package types

import "github.com/compforge/codegraph/internal/ir"

// DirectField selects a proven literal entry after the caller has ruled out overrides.
func DirectField(t ir.Type, field ir.ObjectField, present bool) ir.Selection {
	s := ir.Selection{Receiver: t, Known: true}
	if !present {
		return s
	}
	path := t.Structural.Path
	switch {
	case field.Declaration >= 0:
		target := ir.BindingTarget{Ref: ir.DeclarationRef(path, field.Declaration), Confidence: t.Confidence}
		s.Members = []ir.MethodTarget{{BindingTarget: target}}
	case field.Value.End != 0:
		s.Operand = ir.ExpressionKey{Path: path, Span: field.Value}
		if field.Key.End != 0 {
			s.Property = &ir.PropertySite{SourceLocation: ir.SourceLocation{Path: path, Span: field.Span}, Key: field.Key}
		}
	default:
		return ir.Selection{}
	}
	return s
}
