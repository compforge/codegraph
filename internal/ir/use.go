package ir

import (
	"cmp"
	"slices"

	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/graph"
)

// UseSite identifies one source occurrence in its document by the original
// syntax table and ordinal. Its identity survives refinement. Direct may
// point at an import item even when the binding points at a declaration.
type UseSite struct {
	Form                      pkg.RelationKind
	Ordinal, Owner, Decorated int
	Direct                    *Ref
}

func (u UseSite) IsHeritage() bool {
	return u.Form == pkg.Extends || u.Form == pkg.Implements
}

func (u UseSite) Syntax(f Facts) (string, string, Span) {
	switch u.Form {
	case pkg.Calls:
		c := f.Calls[u.Ordinal]
		return c.Name, c.Receiver, c.Span
	case pkg.Extends, pkg.Implements:
		h := f.TypeRelations[u.Ordinal]
		return h.Name, h.Module, h.Span
	case pkg.UsesResource:
		r := f.ResourceReferences[u.Ordinal]
		return r.Name, r.Receiver, r.Span
	default:
		r := f.References[u.Ordinal]
		return r.Name, r.Receiver, r.Span
	}
}

// Use keeps the whole candidate set together, including an empty set for
// unresolved syntax. A callee token and the enclosing call have distinct sites.
type Use struct {
	graph.ElementState
	pkg.Resolution
	UseSite
	Bindings      []UseBinding
	Qualifier     *Ref // A call's namespace import. Only Direct supplies a navigation target.
	CrossDocument bool // At least one candidate belongs to another document.
	FindingID     int  // One-based index into recorded findings, or zero for no finding.
}

// +spec=A finding belongs to the use that emitted it, even when several uses share a span.
// +link=component://docs/ir/README.md#共享索引
func (g *Graph) RecordUseFinding(u *Use, finding Finding) {
	g.RecordFindings(finding)
	u.FindingID = len(g.recordedFindings)
}

// +spec=Multiple declarations or proofs of one symbol resolve a single use.
// +link=component://docs/ir/README.md#声明与符号身份
func (u *Use) Resolve(x *Index, origin pkg.TargetOrigin, status pkg.ResolutionStatus) {
	if len(u.Bindings) > 0 {
		origin, status = pkg.OriginRepository, x.repositoryStatus(u.Bindings)
	} else if origin.OutsideRepository() {
		status = pkg.StatusResolved
	}
	u.Resolution = pkg.Resolution{Origin: origin, Status: status}
}

func (x *Index) repositoryStatus(bindings []UseBinding) pkg.ResolutionStatus {
	for _, b := range bindings[1:] {
		if !x.sameTarget(bindings[0].Target, b.Target) {
			return pkg.StatusAmbiguous
		}
	}
	return pkg.StatusResolved
}

// ResolutionCounts measures semantic uses before publication limits and
// navigation filtering. Mixed sites count once if any target crosses files.
func (g *Result) ResolutionCounts() []pkg.ResolutionCount {
	counts := map[pkg.Resolution]pkg.ResolutionCount{}
	for _, uses := range g.Uses {
		for _, u := range uses {
			// Structural clauses are budgeted separately from resolution statistics.
			if u.IsHeritage() {
				continue
			}
			c := counts[u.Resolution]
			c.Resolution = u.Resolution
			c.Count++
			if u.CrossDocument {
				c.CrossDocument++
			}
			counts[u.Resolution] = c
		}
	}
	var result []pkg.ResolutionCount
	for _, c := range counts {
		result = append(result, c)
	}
	slices.SortFunc(result, func(a, b pkg.ResolutionCount) int {
		return cmp.Or(cmp.Compare(a.Origin, b.Origin), cmp.Compare(a.Status, b.Status))
	})
	return result
}

// UseBinding attaches roles to a particular target proof. Alternative
// candidates and independent evidence never inherit each other's roles.
type UseBinding struct {
	Target     Ref
	Roles      Role
	Basis      string
	Confidence Confidence
	Location   *SourceLocation
}

// Role is a set. Zero means only the dependency itself has been proven.
type Role uint16

const (
	RoleRead Role = 1 << iota
	RoleWrite
	RoleType
	RoleCall
	RoleCapture
	RoleResource
	RoleDecorator
)

func (u Use) crossesDocument(path string) bool {
	for _, binding := range u.Bindings {
		if binding.Target.Path != "" && binding.Target.Path != path {
			return true
		}
	}
	return false
}

// Occurrence is the navigation view for one role of a use. Edges address
// the canonical relation index, including the existing heritage clauses.
type Occurrence struct {
	UseSite
	Kind  pkg.RelationKind
	Edges []int
}
