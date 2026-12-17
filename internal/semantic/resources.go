package semantic

import (
	"context"
	"github.com/compforge/codegraph/pkg"
)

// BindResources discovers uses for explicitly supplied resource semantics.
func (g *Graph) BindResources(ctx context.Context) error {
	for _, name := range g.Scope.Names {
		f := g.Scope.Files[name]
		for i, ref := range f.ResourceReferences {
			u := Use{UseSite: UseSite{Form: pkg.UsesResource, Ordinal: i, Owner: ref.Owner}}
			if err := ctx.Err(); err != nil {
				return err
			}
			target := DocumentRef(ref.Path)
			_, exists := g.Index.Entities[target]
			if ref.Path == "" || !exists || g.Scope.Files[ref.Path].Gitlink != "" {
				code, detail := "unresolved_resource", "resource path is not statically anchored: "+ref.Expression
				if ref.Path != "" {
					code, detail = "resource_not_loaded", "resource target is not a supplied file Document: "+ref.Path
				}
				g.Gaps = append(g.Gaps, Gap{Code: code, Reference: detail, Relation: "uses_resource", Path: f.Path, Span: ref.Span})
			} else {
				u.Bindings = []UseBinding{{Target: target, Roles: RoleResource, Confidence: Exact, Basis: ref.Basis}}
			}
			g.Uses[name] = append(g.Uses[name], u)
		}
	}
	return nil
}
