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

// AddCallUse transfers the whole candidate set to the durable use.
// +spec=Only the exact callee binding can share the call's targets and finding.
// Link by position after insertion: heritage uses can precede the call and
// later appends can move the backing array.
// +link=component://docs/compiler/pipeline.md#调用点完整性
func (g *Graph) AddCallUse(path string, s *CallSite) (*Use, string) {
	s.dispatchComplete = true
	if len(s.Targets) == 0 {
		g.EvaluateCall(s)
	}
	u := Use{
		UseSite:   UseSite{Form: pkg.Calls, Ordinal: s.Ordinal, Owner: s.Owner},
		Direct:    s.Direct,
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
	use := g.AddUse(path, u)
	if b := s.Callee; b != nil {
		ref := &g.Discovery[path].References[b.Reference]
		if g.BindingFor(*ref) == b {
			ref.callUse = len(g.Uses[path])
		}
	}
	switch {
	case u.Status == pkg.StatusDynamic:
		return use, "dynamic_call"
	case u.Status == pkg.StatusUnresolved && s.Unbound == UnknownCallee:
		return use, "unresolved_call"
	default:
		return use, ""
	}
}
