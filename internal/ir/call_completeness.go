package ir

import (
	"iter"

	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/graph"
)

var _ graph.Element = (*CallSite)(nil)

// +spec=Direct lookup can leave a dynamic operand for value dispatch.
// A checked outside origin is fallback evidence until dispatch finishes.
// Multiple targets close the lookup gap even when SingleCallee rejects them.
// +link=component://docs/compiler/pipeline.md#调用点完整性
func (s *CallSite) TargetGap() graph.GapKind {
	switch {
	case len(s.Targets) != 0 || s.Excluded || s.Unbound == BuiltinCallee || s.Unbound == DisallowedCallee:
		return ""
	case s.dispatchComplete && (s.Origin.OutsideRepository() || s.Unbound == DynamicCallee):
		return ""
	case s.Unbound == UncheckedCallee:
		return UncheckedTarget
	case s.Unbound == PossibleBuiltin:
		return MissingEvidence
	default:
		return MissingTarget
	}
}

func (s *CallSite) Gaps(ctx graph.GapContext) iter.Seq[graph.Gap] {
	return func(yield func(graph.Gap) bool) {
		if kind := s.TargetGap(); kind != "" && ctx.Through != graph.O0 {
			yield(graph.Gap{Kind: kind, Required: graph.O1})
		}
	}
}

// EvaluateCall also initializes the level of a restored, unexamined call.
func (g *Graph) EvaluateCall(s *CallSite) {
	s.Level = graph.EvaluateLevel(s, g.Plan.gapContext())
}

func (g *Graph) RecordUnbound(s *CallSite, kind UnboundCallee) {
	s.Unbound = kind
	if kind == BuiltinCallee {
		s.Origin = pkg.OriginBuiltin
	}
	g.EvaluateCall(s)
}

// CallUse transfers the whole candidate set to the durable use. Dynamic
// dispatch can terminate with a diagnostic and no further work.
// +link=component://docs/compiler/pipeline.md#调用点完整性
func (g *Graph) CallUse(s *CallSite, direct *Ref) (Use, string) {
	s.dispatchComplete = true
	if len(s.Targets) == 0 {
		g.EvaluateCall(s)
	}
	u := Use{
		UseSite:   UseSite{Form: pkg.Calls, Ordinal: s.Ordinal, Owner: s.Owner, Direct: direct},
		Bindings:  s.Targets,
		Qualifier: s.Qualifier,
	}
	origin, status := pkg.OriginUnknown, pkg.StatusUnresolved
	if s.Origin.OutsideRepository() {
		origin = s.Origin
	} else if s.Unbound == DynamicCallee || s.Unbound == DisallowedCallee {
		status = pkg.StatusDynamic
	}
	u.Resolve(g.Index, origin, status)
	switch {
	case u.Status == pkg.StatusDynamic:
		return u, "dynamic_call"
	case u.Status == pkg.StatusUnresolved && s.Unbound == UnknownCallee:
		return u, "unresolved_call"
	default:
		return u, ""
	}
}
