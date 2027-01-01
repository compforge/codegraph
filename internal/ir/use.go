package ir

import (
	"cmp"
	"slices"

	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/graph"
)

// SiteID identifies one syntax row within a source snapshot. A call and
// its callee reference can share both a span and an ordinal.
type SiteID struct {
	Path    string
	Kind    SiteKind
	Ordinal int
}

type SiteKind uint8

const (
	SiteReference SiteKind = iota
	SiteCall
	SiteHeritage
	SiteResource
)

// UseSite carries the original form and lexical context before resolution.
type UseSite struct {
	Form                      pkg.RelationKind
	Ordinal, Owner, Decorated int
}

// ID borrows the document path from the enclosing table. Form is fixed by
// the frontend, while a binding's roles can change during analysis.
// +link=component://docs/ir/README.md#使用位置与候选证据
func (s UseSite) ID(path string) SiteID {
	return SiteID{Path: path, Kind: s.siteKind(), Ordinal: s.Ordinal}
}

func (s UseSite) siteKind() SiteKind {
	switch s.Form {
	case pkg.Calls:
		return SiteCall
	case pkg.Extends, pkg.Implements:
		return SiteHeritage
	case pkg.UsesResource:
		return SiteResource
	}
	return SiteReference
}

func (s UseSite) IsHeritage() bool {
	return s.siteKind() == SiteHeritage
}

func (s UseSite) Syntax(f Facts) (string, string, Span) {
	id := s.ID(f.Path)
	switch id.Kind {
	case SiteCall:
		c := f.Calls[id.Ordinal]
		return c.Name, c.Receiver, c.Span
	case SiteHeritage:
		h := f.TypeRelations[id.Ordinal]
		return h.Name, h.Module, h.Span
	case SiteResource:
		r := f.ResourceReferences[id.Ordinal]
		return r.Name, r.Receiver, r.Span
	default:
		r := f.References[id.Ordinal]
		return r.Name, r.Receiver, r.Span
	}
}

// Use keeps the whole candidate set together, including an empty set for
// unresolved syntax. A callee token and the enclosing call have distinct sites.
type Use struct {
	graph.ElementState
	pkg.Resolution
	UseSite
	Direct        *Ref // Navigation can point to an import even when dispatch reaches its declaration.
	Bindings      []UseBinding
	Qualifier     *Ref // A call's namespace import. Only Direct supplies a navigation target.
	CrossDocument bool // At least one candidate belongs to another document.
	FindingID     int  // One-based index into recorded findings, or zero for no finding.
}

// +spec=A finding belongs to the use that emitted it, even when several uses share a span.
// +link=component://docs/ir/README.md#共享索引
func (g *Graph) RecordUseFinding(u *Use, finding Finding) {
	finding.Owner = SourceRef(finding.Path, u.Owner)
	if finding.Status == pkg.StatusUnresolved {
		finding.DeferredImport = g.deferredImport(finding.Path, u)
	}
	g.RecordFindings(finding)
	u.FindingID = len(g.recordedFindings)
}

// Only the exact import binding or a proven namespace qualifier can
// explain a use. Never infer coverage from a matching name or file.
func (g *Graph) deferredImport(path string, u *Use) string {
	var ref Ref
	switch {
	case u.Direct != nil:
		ref = *u.Direct
	case u.Qualifier != nil:
		ref = *u.Qualifier
	case u.siteKind() == SiteReference && g.Discovery[path] != nil:
		ref = g.Discovery[path].deferredQualifiers[u.Ordinal]
	}
	if ref != (Ref{}) {
		if b := g.Nodes[ref].Binding; b != nil {
			return b.module.deferredImport()
		}
	}
	return ""
}

// +spec=Multiple declarations or proofs of one symbol resolve a single use.
// +link=component://docs/ir/README.md#声明与符号身份
func (u *Use) Resolve(x *Graph, origin pkg.TargetOrigin, status pkg.ResolutionStatus) {
	if len(u.Bindings) > 0 {
		origin, status = pkg.OriginRepository, x.repositoryStatus(u.Bindings)
	} else if origin.OutsideRepository() {
		status = pkg.StatusResolved
	}
	u.Resolution = pkg.Resolution{Origin: origin, Status: status}
}

func (x *Result) repositoryStatus(bindings []UseBinding) pkg.ResolutionStatus {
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
	Target Ref
	Roles  Role
	Evidence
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
	Direct *Ref
	Kind   pkg.RelationKind
	Edges  []int
}
