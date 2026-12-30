package dependency

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
)

// RefineUses adds implicit reads and lexical captures after language rules.
// +spec=Only a bound name with an implicit role can remain a generic use.
// +link=component://docs/compiler/README.md#依赖发现与细化
func RefineUses(ctx context.Context, g *ir.Graph) error {
	for _, path := range g.Scope.Names {
		for j := range g.Uses[path] {
			u := &g.Uses[path][j]
			if err := ctx.Err(); err != nil {
				return err
			}
			needsRole := g.Plan.NeedsRole(u)
			for i := range u.Bindings {
				b := &u.Bindings[i]
				if b.Roles == 0 && needsRole {
					switch u.Form {
					case ir.NameUse, ir.CompositeKeyUse:
						b.Roles = ir.RoleRead
					case ir.CallTargetUse:
						b.Roles = ir.RoleRead
						if g.Index.Nodes[b.Target].IsType() {
							b.Roles = ir.RoleType
						}
					}
				}
				if b.Roles != 0 && b.Roles&(ir.RoleRead|ir.RoleWrite) == 0 {
					continue
				}
				if isCapture(g.Index, ir.SourceRef(path, u.Owner), b.Target) {
					if b.Roles == 0 {
						b.Roles = ir.RoleRead
					}
					b.Roles |= ir.RoleCapture
				}
			}
			if needsRole {
				g.EvaluateUse(u)
			}
		}
	}
	return nil
}

func isCapture(x *ir.Index, source, destination ir.Ref) bool {
	if !source.IsDeclaration() || !destination.IsDeclaration() || source.Path != destination.Path {
		return false
	}
	f := x.Files[source.Path]
	target := f.Declarations[destination.Declaration]
	if target.Kind != "variable" && target.Kind != "constant" {
		return false
	}
	owner := func(i int) int {
		for i >= 0 {
			d := f.Declarations[i]
			if d.IsCallable() {
				return i
			}
			i = d.Parent
		}
		return -1
	}
	sourceOwner, targetOwner := owner(source.Declaration), owner(target.Parent)
	if sourceOwner < 0 || targetOwner < 0 || sourceOwner == targetOwner {
		return false
	}
	for i := f.Declarations[sourceOwner].Parent; i >= 0; i = f.Declarations[i].Parent {
		if i == targetOwner {
			return true
		}
	}
	return false
}
