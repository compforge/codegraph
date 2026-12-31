package ir

import (
	"iter"

	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/graph"
)

// AliasBinding describes one named RHS. Only a resolved repository
// binding has an Edge ordinal in the append-only relation table.
type AliasBinding struct {
	pkg.Resolution
	Edge int
}

func (a *AliasBinding) direct() bool {
	return a != nil && a.Status == pkg.StatusResolved && a.Origin == pkg.OriginRepository
}

// DirectTypeAlias reads one unambiguous hop from the current graph.
// The target may itself be an alias with no known terminal declaration.
func (x *Index) DirectTypeAlias(ref Ref) (BindingTarget, bool) {
	a := x.Nodes[ref].Alias
	if !a.direct() {
		return BindingTarget{}, false
	}
	e := &x.Edges[a.Edge]
	return BindingTarget{Ref: e.Target, Confidence: e.Confidence}, true
}

// ResolveTypeAlias follows only direct name bindings. A missing link,
// conflicting targets or a cycle cannot establish a terminal declaration.
func (x *Index) ResolveTypeAlias(ref Ref) (Ref, bool) {
	if x.Nodes[ref].NodeKind != pkg.TypeAlias {
		return Ref{}, false
	}
	seen := map[Ref]bool{}
	for x.Nodes[ref].NodeKind == pkg.TypeAlias {
		target, ok := x.DirectTypeAlias(ref)
		if !ok || seen[ref] {
			return Ref{}, false
		}
		seen[ref] = true
		ref = target.Ref
	}
	return ref, x.Nodes[ref].IsType()
}

// +spec=Preserve the named declaration on each hop. The ordinary type
// use still owns the occurrence and the sole dependency contribution.
// +link=component://docs/compiler/analysis.md#直接类型别名
func (x *Index) bindTypeAlias(source Ref, span Span, targets []BindingTarget) {
	n := x.Nodes[source]
	if n.NodeKind != pkg.TypeAlias {
		return
	}
	if len(targets) > 1 {
		n.Alias = ambiguousAlias()
		x.Nodes[source] = n
		return
	}
	target := targets[0]
	if target.IsDeclaration() && x.Nodes[target.Ref].IsType() {
		x.AddEvidence(
			EdgeKey{Source: source, Target: target.Ref, Kind: pkg.Aliases, Path: source.Path, Span: span},
			Evidence{Basis: "type_alias", Confidence: target.Confidence},
		)
	}
}

func ambiguousAlias() *AliasBinding {
	return &AliasBinding{Resolution: pkg.Resolution{Origin: pkg.OriginRepository, Status: pkg.StatusAmbiguous}}
}

func (x *Index) indexTypeAlias(id int) {
	e := &x.Edges[id]
	n := x.Nodes[e.Source]
	if n.NodeKind != pkg.TypeAlias {
		return
	}
	a := n.Alias
	if a != nil && a.Status == pkg.StatusAmbiguous {
		return
	}
	if a.direct() && x.Edges[a.Edge].Target != e.Target {
		n.Alias = ambiguousAlias()
	} else {
		n.Alias = &AliasBinding{Resolution: pkg.Resolution{Origin: pkg.OriginRepository, Status: pkg.StatusResolved}, Edge: id}
	}
	x.Nodes[e.Source] = n
}

// +spec=Completeness describes one direct binding, even in a cycle.
// A compound RHS makes no claim about a unique named target.
// +link=component://docs/ir/README.md#直接类型别名完整性
func (a *AliasBinding) gaps(ctx graph.GapContext) iter.Seq[graph.Gap] {
	return func(yield func(graph.Gap) bool) {
		if ctx.Through == graph.O0 {
			return
		}
		switch a.Status {
		case pkg.StatusResolved:
			return
		case pkg.StatusAmbiguous:
			yield(graph.Gap{Kind: AmbiguousTarget, Required: graph.O1})
		default:
			yield(graph.Gap{Kind: MissingTarget, Required: graph.O1})
		}
	}
}

// CompleteTypeAlias runs when discovery has classified the RHS origin.
// A checked builtin or library name needs no repository edge.
func (g *Graph) CompleteTypeAlias(ref Ref, origin pkg.TargetOrigin) {
	n := g.Index.Nodes[ref]
	if n.NodeKind != pkg.TypeAlias {
		return
	}
	if n.Alias == nil {
		status := pkg.StatusUnresolved
		if origin.OutsideRepository() {
			status = pkg.StatusResolved
		}
		n.Alias = &AliasBinding{Resolution: pkg.Resolution{Origin: origin, Status: status}}
	}
	n.Level = graph.EvaluateLevel(n, g.Plan.gapContext())
	g.Index.Nodes[ref] = n
}
