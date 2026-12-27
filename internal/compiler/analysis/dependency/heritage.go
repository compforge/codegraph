package dependency

import (
	"context"

	"github.com/compforge/codegraph/internal/compiler/ir"
	"github.com/compforge/codegraph/pkg"
)

// BindHeritage records explicit bases before hierarchy lookup and method contracts.
// +spec=Each source clause keeps its original ordinal, including unsupported
// and external bases. Derived contracts have no source use.
// +link=component://docs/compiler/ir.md#使用位置与候选证据
func BindHeritage(ctx context.Context, g *ir.Graph, paths []string, limit int, lookup func(ir.Facts, ir.TypeRelation, int) ([]ir.BindingTarget, error)) error {
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		f := g.Scope.Files[path]
		for i, h := range f.TypeRelations {
			if err := ctx.Err(); err != nil {
				return err
			}
			u := ir.Use{UseSite: ir.UseSite{Form: pkg.RelationKind(h.Kind), Ordinal: i, Owner: h.Owner}}
			origin := g.Scope.Resolution.TypeRelationOrigin(path, h)
			switch {
			case h.Blocked:
				u.Resolve(g.Index, pkg.OriginUnknown, pkg.StatusUnsupported)
			case origin.OutsideRepository():
				u.Resolve(g.Index, origin, pkg.StatusResolved)
			default:
				targets, err := lookup(f, h, limit)
				if err != nil {
					return err
				}
				if len(targets) > limit {
					return ir.ErrEdgeLimit
				}
				limit -= len(targets)
				for _, target := range targets {
					b := ir.UseBinding{Target: target.Ref, Roles: ir.RoleType, Confidence: target.Confidence, Basis: h.Basis}
					g.Index.Add(heritageEdge(path, h.Span, u.UseSite, b))
					if err := g.Index.Err(); err != nil {
						return err
					}
					u.Bindings = append(u.Bindings, b)
				}
				u.Resolve(g.Index, origin, pkg.StatusUnresolved)
				if len(targets) == 0 {
					g.RecordUseGap(&u, ir.Gap{Resolution: u.Resolution, Path: path, Code: "unresolved_type_relation", Reference: h.Name, Relation: h.Kind, Span: h.Span})
				}
			}
			g.Uses[path] = append(g.Uses[path], u)
		}
	}
	return nil
}

func heritageEdge(path string, span ir.Span, site ir.UseSite, b ir.UseBinding) ir.Edge {
	return ir.Edge{Source: ir.SourceRef(path, site.Owner), Target: b.Target, Kind: site.Form,
		Path: path, Span: span, Basis: b.Basis, Confidence: b.Confidence}
}
