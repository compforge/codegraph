package module

import (
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +spec=A missing property rules out an interface only when each written
// base has a unique binding and a complete body. Cache only per build.
// +link=component://docs/analysis.md#联合类型筛选
func (v *valueResolver) properties(t ir.Type) (map[string]bool, error) {
	ref := t.Symbol.Anchor
	if !ref.IsDeclaration() {
		return v.directProperties(t), nil
	}
	f := v.files[ref.Path]
	at := f.Declarations[ref.Declaration].NameSpan
	if f.Values == nil || len(f.Values.PropertyBases[at]) == 0 {
		return v.directProperties(t), nil
	}
	if props, ok := v.inheritedProperties[ref]; ok {
		return props, nil
	}
	props := map[string]bool{}
	complete, err := v.collectProperties(ref, props, map[ir.Ref]bool{})
	if err != nil {
		return nil, err
	}
	if !complete {
		props = nil
	}
	if v.inheritedProperties == nil {
		v.inheritedProperties = map[ir.Ref]map[string]bool{}
	}
	v.inheritedProperties[ref] = props
	return props, nil
}

// A completed ancestor can be shared by a diamond. Re-entering an active
// ancestor is a cycle, not evidence that the remaining fields are absent.
func (v *valueResolver) collectProperties(ref ir.Ref, props map[string]bool, visited map[ir.Ref]bool) (bool, error) {
	if done, seen := visited[ref]; seen {
		return done, nil
	}
	if err := v.ctx.Err(); err != nil {
		return false, err
	}
	f := v.files[ref.Path]
	at := f.Declarations[ref.Declaration].NameSpan
	if f.Values == nil || f.Values.Properties[at] == nil {
		return false, nil
	}
	body, bases := f.Values.Properties[at], f.Values.PropertyBases[at]
	if err := v.graph.Values.Charge(1 + len(body) + len(bases)); err != nil {
		return false, err
	}
	visited[ref] = false
	for name, required := range body {
		props[name] = props[name] || required
	}
	// Two candidates at one span cannot compensate for a missing clause.
	targets := make(map[ir.Span]ir.Ref, len(bases))
	for _, edge := range v.graph.Hierarchy.Clauses(ref) {
		if edge.Kind != pkg.Extends || len(targets) >= len(bases) {
			return false, nil
		}
		if _, ambiguous := targets[edge.Span]; ambiguous {
			return false, nil
		}
		targets[edge.Span] = edge.Target
	}
	for _, span := range bases {
		target, bound := targets[span]
		if !bound {
			return false, nil
		}
		if ok, err := v.collectProperties(target, props, visited); err != nil || !ok {
			return false, err
		}
	}
	visited[ref] = true
	return true, nil
}

func (v *valueResolver) shapeSite(t ir.Type) ir.ExpressionKey {
	key := t.Structural
	if ref := t.Symbol.Anchor; ref.IsDeclaration() {
		key.Path = ref.Path
		key.Span = v.files[ref.Path].Declarations[ref.Declaration].NameSpan
	}
	return key
}

func (v *valueResolver) directProperties(t ir.Type) map[string]bool {
	if model := v.library.Types[t.Intrinsic]; len(t.Layers) == 0 && model.Closed {
		fields := model.Properties
		props := make(map[string]bool, len(fields))
		for name := range fields {
			props[name] = true
		}
		return props
	}
	key := v.shapeSite(t)
	if flow := v.files[key.Path].Values; flow != nil && len(flow.PropertyBases[key.Span]) == 0 {
		return flow.Properties[key.Span]
	}
	return nil
}
