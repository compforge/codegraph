package ir

import (
	"iter"

	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/graph"
)

var _ graph.Element = (*Use)(nil)

// +spec=Only an implicit name with entirely local candidates can defer
// its role to O2. A single cross-document proof promotes the whole site.
// +link=component://docs/ir/README.md#使用位置完整性
func (u *Use) gap(ctx graph.GapContext) graph.Gap {
	if ctx.Through == graph.O0 {
		return graph.Gap{}
	}
	if len(u.Bindings) == 0 {
		switch {
		case u.Origin.OutsideRepository(), u.Status == pkg.StatusDynamic:
			return graph.Gap{}
		case u.Status == pkg.StatusUnsupported:
			return graph.Gap{Kind: MissingEvidence, Required: graph.O1}
		default:
			return graph.Gap{Kind: MissingTarget, Required: graph.O1}
		}
	}
	required := graph.O1
	if u.Form == NameUse && !u.CrossDocument {
		if ctx.Through != graph.O2 {
			return graph.Gap{}
		}
		required = graph.O2
	}
	for i := range u.Bindings {
		if u.Bindings[i].Roles == 0 {
			return graph.Gap{Kind: MissingRole, Required: required}
		}
	}
	return graph.Gap{}
}

func (u *Use) Gaps(ctx graph.GapContext) iter.Seq[graph.Gap] {
	return func(yield func(graph.Gap) bool) {
		if gap := u.gap(ctx); gap.Kind != "" {
			yield(gap)
		}
	}
}

func (p AnalysisPlan) NeedsRole(u *Use) bool {
	return u.gap(p.gapContext()).Kind == MissingRole
}

// AddUse records the complete candidate set. Refinement can add roles
// to these proofs but cannot change their targets.
func (g *Graph) AddUse(path string, u Use) *Use {
	u.CrossDocument = u.crossesDocument(path)
	uses := append(g.Uses[path], u)
	g.Uses[path] = uses
	site := &uses[len(uses)-1]
	g.EvaluateUse(site)
	return site
}

func (g *Graph) EvaluateUse(u *Use) {
	u.Level = graph.EvaluateLevel(u, g.Plan.gapContext())
}
