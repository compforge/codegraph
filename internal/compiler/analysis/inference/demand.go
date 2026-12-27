package inference

import (
	"context"
	"slices"

	"github.com/compforge/codegraph/internal/compiler/ir"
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
		if len(g.MemberUses[path]) == 0 {
			continue
		}
		f := g.Scope.Files[path]
		g.MemberUses[path] = slices.DeleteFunc(g.MemberUses[path], func(i int) bool {
			r := f.References[i]
			if r.UseKind() != ir.NameUse || r.Name == "" || docs.MayCross(path, r.Name) {
				return false
			}
			if g.OmittedMemberReads[path] == nil {
				g.OmittedMemberReads[path] = make(map[int]bool)
			}
			g.OmittedMemberReads[path][i] = true
			return true
		})
	}
	return nil
}
