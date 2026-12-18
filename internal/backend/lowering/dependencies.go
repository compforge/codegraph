// Package lowering translates semantic bindings into graph relations.
package lowering

import (
	"context"
	"iter"
	"slices"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// Dependencies turns resolved uses into edges and navigation records.
// +spec=Lower each binding at its known precision. A refined binding
// never consumes another edge or proof for the generic uses relation.
// +link=component://docs/compiler.md#依赖发现与细化
func Dependencies(ctx context.Context, g *ir.Graph) error {
	for _, path := range g.Scope.Names {
		f := g.Scope.Files[path]
		for _, u := range g.Uses[path] {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := lower(g.Index, f, u, g.Plan.Navigation(path, u)); err != nil {
				return err
			}
		}
	}
	return nil
}

func lower(x *ir.Index, f ir.Facts, u ir.Use, navigation bool) error {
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
			occurrences = append(occurrences, ir.Occurrence{UseSite: u.UseSite, Kind: kind})
		}
		if id >= 0 && !slices.Contains(occurrences[i].Edges, id) {
			occurrences[i].Edges = append(occurrences[i].Edges, id)
		}
	}
	// Unresolved syntax can still be navigated. It cannot prove an edge.
	if len(u.Bindings) == 0 {
		switch u.Form {
		case ir.NameUse, ir.CompositeKeyUse:
			record(pkg.Reads, -1)
		case ir.ReadWriteUse:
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
		for kind := range kinds(b.Roles) {
			e := ir.Edge{Source: ir.SourceRef(f.Path, u.Owner), Target: b.Target, Kind: kind, Path: f.Path, Span: at,
				Evidence: []ir.Evidence{{Basis: b.Basis, Confidence: b.Confidence, Location: b.Location}}}
			x.Add(e)
			if err := x.Err(); err != nil {
				return err
			}
			if navigation {
				record(kind, x.EdgeID(e))
			}
		}
	}
	if len(occurrences) > start {
		x.Occurrences[f.Path] = occurrences
	}
	return nil
}

func kinds(roles ir.Role) iter.Seq[pkg.RelationKind] {
	return func(yield func(pkg.RelationKind) bool) {
		if roles == 0 {
			yield(pkg.Uses)
			return
		}
		for _, item := range [...]struct {
			role ir.Role
			kind pkg.RelationKind
		}{
			{ir.RoleRead, pkg.Reads}, {ir.RoleWrite, pkg.Writes}, {ir.RoleType, pkg.UsesType},
			{ir.RoleCall, pkg.Calls}, {ir.RoleCapture, pkg.Captures}, {ir.RoleResource, pkg.UsesResource}, {ir.RoleDecorator, pkg.Decorates},
		} {
			if roles&item.role != 0 && !yield(item.kind) {
				return
			}
		}
	}
}
