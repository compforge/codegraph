package types

import "github.com/compforge/codegraph/internal/ir"

// ObjectLookup resolves one key. Each spread reads its operand through
// the active solver, retaining the source receiver for substitution.
type ObjectLookup struct {
	Projection
	AtRead   func(ir.ExpressionKey, ir.Type, string, ir.Selection) (ir.Selection, error)
	Literal  func(ir.ExpressionKey) (ir.ObjectLiteral, bool)
	Apparent func(ir.Type) (ir.Type, error)
	// A record may have a known member even when its full shape is open.
	Record  func(ir.Type) (map[string]bool, bool)
	Members func(ir.Type, string) ([]ir.MethodTarget, error)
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
	if filter := obj.Filter; filter != nil {
		if err := p.Charge(len(filter.Names)); err != nil {
			return ir.Selection{}, err
		}
		if !filter.Allows(name) {
			return ir.Selection{Receiver: t, Known: true}, nil
		}
	}
	site := t.Structural
	field, direct := obj.Fields[name]
	if field.AfterSpreads == len(obj.Spreads) {
		return DirectField(t, field, direct), nil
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
	defer func() {
		if !visited[key].Known() {
			delete(visited, key)
		}
	}()
	// +spec=For each missing alternative, continue at the previous write.
	// Keep the present values once, independent of the number of paths.
	// +link=component://docs/analysis.md#成员值流
	var pending ir.Selection
	for i := len(obj.Spreads) - 1; i >= field.AfterSpreads; i-- {
		if err := p.Charge(1); err != nil {
			return ir.Selection{}, err
		}
		s, err := p.spread(t, obj.Spreads[i], name, soleSource && !direct && i == 0, visited)
		if err != nil || !s.Known {
			return ir.Selection{}, err
		}
		if !s.HasResult() {
			continue
		}
		if !s.Optional || s.Writes != nil && !s.Writes.Initial {
			return spreadFallback(pending, s), nil
		}
		if s.Writes != nil {
			// A conditional mutation may have replaced an absent key.
			// Its paths cannot be split into present and missing here.
			if direct || i > 0 || pending.Optional {
				return ir.Selection{}, nil
			}
			return s, nil
		}
		if !pending.Optional {
			pending = ir.Selection{Receiver: t, Known: true, Optional: true, Parts: s.Parts}
		} else if err := p.appendAlternatives(&pending, s); err != nil {
			return ir.Selection{}, err
		}
	}
	if !direct && !pending.Optional {
		visited[key] = t
	}
	return spreadFallback(pending, DirectField(t, field, direct)), nil
}

// Flatten only the present alternatives. A missing branch must remain
// available for the next earlier spread, including inside nested choices.
func (p ObjectLookup) appendAlternatives(out *ir.Selection, s ir.Selection) error {
	if err := p.Charge(len(s.Parts)); err != nil {
		return err
	}
	out.Parts = append(out.Parts, s.Parts...)
	return nil
}

func spreadFallback(pending, prior ir.Selection) ir.Selection {
	if !pending.Optional || !prior.Known {
		return prior
	}
	if prior.HasResult() {
		pending.Parts = append(pending.Parts, prior)
		pending.Optional = false
	}
	return pending
}

// +spec=Enumeration can follow a chain of pure object copies. Extra
// fields or spreads could introduce a different value type. No named
// property or index signature is added to the copy.
// +link=component://docs/analysis.md#索引签名
func (p ObjectLookup) EnumerationSource(t ir.Type) (ir.Type, error) {
	seen := map[ir.ExpressionKey]bool{}
	for t.Structural.Path != "" && len(t.Layers) == 0 && len(t.Filters) == 0 {
		obj, ok := p.Literal(t.Structural)
		if !ok || obj.Filter != nil || len(obj.Fields) != 0 || len(obj.Spreads) != 1 {
			break
		}
		if seen[t.Structural] {
			return ir.Type{}, nil
		}
		seen[t.Structural] = true
		if err := p.Charge(1); err != nil {
			return ir.Type{}, err
		}
		base, err := p.spreadSource(t, ir.ExpressionKey{Path: t.Structural.Path, Span: obj.Spreads[0]})
		if err != nil || !base.Known() {
			return ir.Type{}, err
		}
		t = base
	}
	return t, nil
}

func (p ObjectLookup) spreadSource(t ir.Type, site ir.ExpressionKey) (ir.Type, error) {
	if site.End == 0 {
		return ir.Type{}, nil
	}
	base, err := p.Read(site)
	if err != nil || !base.Known() {
		return ir.Type{}, err
	}
	base, err = Substitute(base, t.Bindings, p.Read, p.Charge)
	if err != nil || !base.Known() {
		return ir.Type{}, err
	}
	if base.Parameter.Valid() || base.Compound != nil {
		base, err = p.Apparent(base)
		if err != nil || !base.Known() {
			return ir.Type{}, err
		}
	}
	base.Confidence = base.Confidence.Weaker(t.Confidence)
	return base, nil
}

func (p ObjectLookup) spread(t ir.Type, at ir.Span, name string, soleSource bool, visited map[evaluationKey]ir.Type) (ir.Selection, error) {
	site := ir.ExpressionKey{Path: t.Structural.Path, Span: at}
	base, err := p.spreadSource(t, site)
	if err != nil || !base.Known() {
		return ir.Selection{}, err
	}
	if len(base.Layers) == 0 && (base.Intrinsic == ir.Null || base.Intrinsic == ir.Undefined) {
		return ir.Selection{Receiver: base, Known: true}, nil
	}
	s, err := p.spreadField(base, name, soleSource, visited)
	if base.Nullable && s.HasResult() && !s.Optional {
		s = ir.Selection{Receiver: t, Known: true, Optional: true, Parts: []ir.Selection{s}}
	}
	if err != nil || !s.Known || p.AtRead == nil {
		return s, err
	}
	return p.AtRead(site, base, name, s)
}

// +spec=Only fresh literal alternatives can prove partial presence. Keep each
// contributing receiver so substitutions and property evidence stay local.
// +link=component://docs/analysis.md#成员值流
func (p ObjectLookup) spreadField(base ir.Type, name string, soleSource bool, visited map[evaluationKey]ir.Type) (ir.Selection, error) {
	if len(base.Layers) != 0 || !base.AllowsMember(name) {
		return ir.Selection{}, nil
	}
	if c := base.Compound; c != nil {
		if c.Kind != ir.Union {
			return ir.Selection{}, nil
		}
		if err := p.Charge(len(c.Parts)); err != nil {
			return ir.Selection{}, err
		}
		out := ir.Selection{Receiver: base, Known: true}
		for _, part := range c.Parts {
			part.Confidence = part.Confidence.Weaker(base.Confidence)
			s, err := p.spreadField(part, name, soleSource, visited)
			if err != nil || !s.Known {
				return ir.Selection{}, err
			}
			switch {
			case !s.HasResult():
				out.Optional = true
			case s.Optional:
				if s.Writes != nil {
					return ir.Selection{}, nil
				}
				if err := p.appendAlternatives(&out, s); err != nil {
					return ir.Selection{}, err
				}
				out.Optional = true
			default:
				out.Parts = append(out.Parts, s)
			}
		}
		if len(out.Parts) == 0 {
			out.Optional = false
		} else if out.Optional && !base.Fresh {
			return ir.Selection{}, nil
		}
		return out, nil
	}
	if base.Structural.Path != "" {
		if nested, ok := p.Literal(base.Structural); ok {
			return p.selectField(base, nested, name, soleSource, visited)
		}
	}
	shape, record := p.Record(base)
	if !record || shape == nil && !soleSource {
		return ir.Selection{}, nil
	}
	required, present := shape[name]
	if shape != nil && !present {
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
