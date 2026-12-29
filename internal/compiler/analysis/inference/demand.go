package inference

import (
	"context"
	"slices"

	"github.com/compforge/codegraph/internal/ir"
)

// +spec=O1 can omit a standalone read only after lexical and import binding
// leave a named selector whose possible endpoints cannot cross documents.
// +why=Calls and stores can carry a different symbol through a local property.
// The solver can still demand the selector as an input to any other proof.
// +link=component://docs/compiler/pipeline.md#成员读取的推导需求
func PlanMemberReads(ctx context.Context, g *ir.Graph, paths []string) error {
	if !g.Plan.DemandDriven {
		return nil
	}
	docs, err := g.Index.MemberDocuments(ctx)
	if err != nil {
		return err
	}
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(g.Preparation.MemberUses[path]) == 0 {
			continue
		}
		f := g.Scope.Files[path]
		g.Preparation.MemberUses[path] = slices.DeleteFunc(g.Preparation.MemberUses[path], func(i int) bool {
			r := f.References[i]
			if r.UseKind() != ir.NameUse || r.Name == "" || docs.MayCross(path, r.Name) {
				return false
			}
			if g.Preparation.OmittedMemberReads[path] == nil {
				g.Preparation.OmittedMemberReads[path] = make(map[int]bool)
			}
			g.Preparation.OmittedMemberReads[path][i] = true
			return true
		})
	}
	return nil
}
