package types

import "github.com/compforge/codegraph/internal/ir"

// ObjectLookup resolves one key. Each spread reads its operand through
// the active solver, retaining the source receiver for substitution.
type ObjectLookup struct {
	Projection
	Literal    func(ir.ExpressionKey) (ir.ObjectLiteral, bool)
	Properties func(ir.Type) map[string]bool
	Members    func(ir.Type, string) ([]ir.MethodTarget, error)
}

func (p ObjectLookup) Select(t ir.Type, name string) (ir.Selection, error) {
	if t.Structural.Path != "" && len(t.Layers) == 0 && t.AllowsMember(name) {
		if obj, ok := p.Literal(t.Structural); ok {
			return p.selectField(t, obj, name, true, make(map[evaluationKey]ir.Type))
		}
	}
	members, err := p.Members(t, name)
	return ir.Selection{Receiver: t, Known: true, Members: members}, err
}

// +spec=Only proven absence permits an earlier write to supply the requested key.
// +link=component://docs/analysis.md#对象字面量
func (p ObjectLookup) selectField(t ir.Type, obj ir.ObjectLiteral, name string, soleSource bool, visited map[evaluationKey]ir.Type) (ir.Selection, error) {
	site := t.Structural
	field, direct := obj.Fields[name]
	if field.AfterSpreads == len(obj.Spreads) {
		return directField(t, field, direct), nil
	}

	// A literal can be spread repeatedly in a DAG. Cache only absence,
	// scoped to this name and this solver visit. A zero type marks a cycle.
	key := evaluationKey{expression: ir.SourceLocation{Path: site.Path, Span: site.Span}}
	if len(t.Bindings) != 0 {
		key.application = t.Bindings[0].Application
	}
	if prev, ok := visited[key]; ok {
		if !prev.Known() {
			return ir.Selection{}, nil
		}
		if prev.SameType(t) {
			return ir.Selection{Receiver: t, Known: true}, nil
		}
	}
	visited[key] = ir.Type{}
	for i := len(obj.Spreads) - 1; i >= field.AfterSpreads; i-- {
		if err := p.Charge(1); err != nil {
			return ir.Selection{}, err
		}
		s, err := p.spread(t, obj.Spreads[i], name, soleSource && !direct && i == 0, visited)
		if err != nil || !s.Known || s.HasResult() {
			return s, err
		}
	}
	if !direct {
		visited[key] = t
	}
	return directField(t, field, direct), nil
}

func (p ObjectLookup) spread(t ir.Type, at ir.Span, name string, soleSource bool, visited map[evaluationKey]ir.Type) (ir.Selection, error) {
	if at.End == 0 {
		return ir.Selection{}, nil
	}
	base, err := p.Read(ir.ExpressionKey{Path: t.Structural.Path, Span: at})
	if err != nil || !base.Known() {
		return ir.Selection{}, err
	}
	base, err = Substitute(base, t.Bindings, p.Read, p.Charge)
	if err != nil || !base.Known() || len(base.Layers) != 0 || !base.AllowsMember(name) {
		return ir.Selection{}, err
	}
	base.Confidence = base.Confidence.Weaker(t.Confidence)
	if base.Structural.Path != "" {
		if nested, ok := p.Literal(base.Structural); ok {
			return p.selectField(base, nested, name, soleSource, visited)
		}
	}
	shape := p.Properties(base)
	if shape == nil {
		return ir.Selection{}, nil
	}
	required, present := shape[name]
	if !present {
		return ir.Selection{Receiver: base, Known: true}, nil
	}
	// An optional key has a unique declaration when there is no earlier
	// write to fall back to, including in the enclosing object literal.
	if !soleSource && !base.Presence.Required(required) {
		return ir.Selection{}, nil
	}
	members, err := p.Members(base, name)
	if err != nil || len(members) != 1 {
		return ir.Selection{}, err
	}
	return ir.Selection{Receiver: base, Known: true, Members: members}, nil
}

func directField(t ir.Type, field ir.ObjectField, present bool) ir.Selection {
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
			s.Property = &ir.SourceLocation{Path: path, Span: field.Key}
		}
	default:
		return ir.Selection{}
	}
	return s
}
