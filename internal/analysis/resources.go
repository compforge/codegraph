package analysis

import "context"

// BindResources adds operations for explicitly supplied resource semantics.
func (g *SemanticGraph) BindResources(ctx context.Context) error {
	for _, name := range g.Scope.Names {
		f := g.Scope.Files[name]
		for i, ref := range f.ResourceReferences {
			op := Operation{Use: Use{Kind: "uses_resource", Ordinal: i, Owner: ref.Owner}}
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
				op.Targets = []TargetProof{{Target: target, Confidence: Exact, Basis: ref.Basis}}
			}
			g.Operations[name] = append(g.Operations[name], op)
		}
	}
	return nil
}
