package dependency

import (
	"context"
	"fmt"
	"iter"
	"math/bits"
	"slices"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// Finalize records canonical edges and their navigation occurrences.
// +spec=Explicit heritage clauses keep their existing edges at every
// navigation level. Refined uses contribute just their proven roles.
// +link=component://docs/compiler/README.md#依赖发现与细化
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
	out, err := prepareOutput(ctx, g)
	if err != nil {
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

// +why=One binding can contribute several roles. Proofs may share an
// edge, and candidates at a site share one occurrence per navigable role.
// These estimates only size the tables. recordUse determines their contents.
// +link=component://docs/resource.md#关系存储
func prepareOutput(ctx context.Context, g *ir.Graph) (map[string][]ir.Occurrence, error) {
	out := make(map[string][]ir.Occurrence)
	edges := 0
	for _, path := range g.Scope.Names {
		sites := 0
		for _, u := range g.Uses[path] {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if u.IsHeritage() {
				// Heritage edges were registered before resolution.
				sites++
				continue
			}
			var roles ir.Role
			for _, b := range u.Bindings {
				edges += max(1, bits.OnesCount16(uint16(b.Roles)))
				roles |= b.Roles
			}
			if !g.Plan.Navigation(path, u) {
				continue
			}
			if len(u.Bindings) == 0 {
				sites += len(unresolvedKinds(u.Form))
			} else {
				sites += bits.OnesCount16(uint16(roles))
			}
		}
		if sites > 0 {
			out[path] = make([]ir.Occurrence, 0, sites)
		}
	}
	g.Index.GrowEdges(edges)
	return out, nil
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
		for _, kind := range unresolvedKinds(u.Form) {
			record(kind, -1)
		}
		if len(occurrences) > start {
			out[f.Path] = occurrences
		}
		return nil
	}
	_, _, at := u.Syntax(f)
	for _, b := range u.Bindings {
		if u.IsHeritage() {
			id, ok := x.EdgeID(u.HeritageEdge(f.Path, at, b))
			if !ok {
				return fmt.Errorf("%s: missing %s edge for clause %d", f.Path, u.Form, u.Ordinal)
			}
			record(u.Form, id)
			continue
		}
		for kind := range kinds(b.Roles) {
			e := ir.Edge{Edge: ir.SourceRef(f.Path, u.Owner).To(b.Target), RelationKind: kind, Path: f.Path, Span: at,
				Evidence: []ir.Evidence{{Basis: b.Basis, Confidence: b.Confidence, Location: b.Location}}}
			if kind == pkg.Decorates {
				e.RelationKind = ir.DecoratorBinding
			}
			x.Add(e)
			if err := x.Err(); err != nil {
				return err
			}
			if navigation {
				id, _ := x.EdgeID(e) // Add succeeded.
				record(kind, id)
			}
		}
	}
	if len(occurrences) > start {
		out[f.Path] = occurrences
	}
	return nil
}

func unresolvedKinds(form pkg.RelationKind) []pkg.RelationKind {
	switch form {
	case ir.NameUse, ir.CompositeKeyUse:
		return []pkg.RelationKind{pkg.Reads}
	case ir.ReadWriteUse:
		return []pkg.RelationKind{pkg.Reads, pkg.Writes}
	}
	if form.OccurrenceKind() == "" {
		return nil
	}
	return []pkg.RelationKind{form}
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
