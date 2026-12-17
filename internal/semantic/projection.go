package semantic

import (
	"context"
	"slices"

	"github.com/compforge/codegraph/pkg"
)

// Occurrence is the navigation view for one role of a use. Edges address
// the canonical relation index, including the existing heritage clauses.
type Occurrence struct {
	UseSite
	Kind  pkg.RelationKind
	Edges []int
}

// Explicit type clauses are structural edges from the heritage pass. Derived method
// contracts do not introduce a new source occurrence.
func (g *Graph) RecordTypeUses(ctx context.Context) error {
	for _, path := range g.Scope.Names {
		f := g.Scope.Files[path]
		for i, h := range f.TypeRelations {
			if err := ctx.Err(); err != nil {
				return err
			}
			kind := pkg.RelationKind(h.Kind)
			var ids []int
			for id, e := range g.Hierarchy.Clauses(SourceRef(path, h.Owner)) {
				if e.Kind == kind && e.Span == h.Span {
					ids = append(ids, id)
				}
			}
			direct := directImport(g.Index, f, h.Name, h.Module, h.Span, h.Space, !h.Blocked)
			site := UseSite{Form: kind, Ordinal: i, Owner: h.Owner, Direct: direct}
			g.Index.Occurrences[path] = append(g.Index.Occurrences[path], Occurrence{UseSite: site, Kind: kind, Edges: ids})
		}
	}
	return nil
}

// +spec=Project each binding at its known precision. A refined binding
// never consumes another edge or proof for the generic uses relation.
// +link=component://docs/compiler.md#依赖发现与细化
func (g *Graph) Project(ctx context.Context) error {
	for _, path := range g.Scope.Names {
		f := g.Scope.Files[path]
		for _, u := range g.Uses[path] {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := g.Index.project(f, u, g.Plan.navigation(path, u)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (x *Index) project(f Facts, u Use, navigation bool) error {
	occurrences := x.Occurrences[f.Path]
	start := len(occurrences)
	record := func(kind pkg.RelationKind, id int) {
		if !navigation || kind.OccurrenceKind() == "" {
			return
		}
		i := start
		for i < len(occurrences) && occurrences[i].Kind != kind {
			i++
		}
		if i == len(occurrences) {
			occurrences = append(occurrences, Occurrence{UseSite: u.UseSite, Kind: kind})
		}
		if id >= 0 && !slices.Contains(occurrences[i].Edges, id) {
			occurrences[i].Edges = append(occurrences[i].Edges, id)
		}
	}
	// Unresolved syntax can still be navigated. It cannot prove an edge.
	if len(u.Bindings) == 0 {
		switch u.Form {
		case NameUse, CompositeKeyUse:
			record(pkg.Reads, -1)
		case ReadWriteUse:
			record(pkg.Reads, -1)
			record(pkg.Writes, -1)
		default:
			record(u.Form, -1)
		}
		if len(occurrences) > start {
			x.Occurrences[f.Path] = occurrences
		}
		return nil
	}
	_, _, at := u.Syntax(f)
	for _, b := range u.Bindings {
		for kind := range b.Roles.kinds {
			e := Edge{Source: SourceRef(f.Path, u.Owner), Target: b.Target, Kind: kind, Path: f.Path, Span: at,
				Evidence: []Evidence{{Basis: b.Basis, Confidence: b.Confidence, Location: b.Location}}}
			x.Add(e)
			if err := x.Err(); err != nil {
				return err
			}
			if navigation {
				record(kind, x.edgeIDs[edgeKey{e.Source, e.Target, e.Kind, e.Path, e.Span}])
			}
		}
	}
	if len(occurrences) > start {
		x.Occurrences[f.Path] = occurrences
	}
	return nil
}

func (roles Role) kinds(yield func(pkg.RelationKind) bool) {
	if roles == 0 {
		yield(pkg.Uses)
		return
	}
	for _, item := range [...]struct {
		role Role
		kind pkg.RelationKind
	}{
		{RoleRead, pkg.Reads}, {RoleWrite, pkg.Writes}, {RoleType, pkg.UsesType},
		{RoleCall, pkg.Calls}, {RoleCapture, pkg.Captures}, {RoleResource, pkg.UsesResource}, {RoleDecorator, pkg.Decorates},
	} {
		if roles&item.role != 0 && !yield(item.kind) {
			return
		}
	}
}
