package dependency

import (
	"context"
	"iter"
	"slices"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// Finalize records canonical edges and their navigation occurrences.
// +spec=Explicit heritage clauses keep their existing edges at every
// navigation level. Refined uses contribute just their proven roles.
// +link=component://docs/compiler.md#依赖发现与细化
func Finalize(ctx context.Context, g *ir.Graph) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := g.Index.Err(); err != nil {
		return err
	}
	if g.Plan.StructureOnly || g.Index.Occurrences != nil {
		return nil
	}
	// A failed run cannot expose a partially populated navigation table.
	out := make(map[string][]ir.Occurrence)
	if err := recordTypeUses(ctx, g, out); err != nil {
		return err
	}
	for _, path := range g.Scope.Names {
		f := g.Scope.Files[path]
		for _, u := range g.Uses[path] {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := recordUse(g.Index, f, u, g.Plan.Navigation(path, u), out); err != nil {
				return err
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	g.Index.Occurrences = out
	return nil
}

// Explicit type clauses are structural edges from the heritage pass. Derived method
// contracts do not introduce a new source occurrence.
func recordTypeUses(ctx context.Context, g *ir.Graph, out map[string][]ir.Occurrence) error {
	for _, path := range g.Scope.Names {
		f := g.Scope.Files[path]
		for i, h := range f.TypeRelations {
			if err := ctx.Err(); err != nil {
				return err
			}
			kind := pkg.RelationKind(h.Kind)
			var ids []int
			for id, e := range g.Hierarchy.Clauses(ir.SourceRef(path, h.Owner)) {
				if e.Kind == kind && e.Span == h.Span {
					ids = append(ids, id)
				}
			}
			direct := directImport(g.Index, f, h.Name, h.Module, h.Span, h.Space, !h.Blocked)
			site := ir.UseSite{Form: kind, Ordinal: i, Owner: h.Owner, Direct: direct}
			out[path] = append(out[path], ir.Occurrence{UseSite: site, Kind: kind, Edges: ids})
		}
	}
	return nil
}

func recordUse(x *ir.Index, f ir.Facts, u ir.Use, navigation bool, out map[string][]ir.Occurrence) error {
	occurrences := out[f.Path]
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
			out[f.Path] = occurrences
		}
		return nil
	}
	_, _, at := u.Syntax(f)
	for _, b := range u.Bindings {
		for kind := range kinds(b.Roles) {
			e := ir.Edge{Source: ir.SourceRef(f.Path, u.Owner), Target: b.Target, Kind: kind, Path: f.Path, Span: at,
				Evidence: []ir.Evidence{{Basis: b.Basis, Confidence: b.Confidence, Location: b.Location}}}
			if kind == pkg.Decorates {
				e.Kind = ir.DecoratorBinding
			}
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
		out[f.Path] = occurrences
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
