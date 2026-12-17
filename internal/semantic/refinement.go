package semantic

import "context"

// RefineUses adds implicit reads and lexical captures after language rules.
// +spec=Only a bound name with an implicit role can remain a generic use.
// +link=component://docs/compiler.md#依赖发现与细化
func (g *Graph) RefineUses(ctx context.Context) error {
	for _, path := range g.Scope.Names {
		for _, u := range g.Uses[path] {
			if err := ctx.Err(); err != nil {
				return err
			}
			deferName := g.Plan.DeferName(path, u)
			for i := range u.Bindings {
				b := &u.Bindings[i]
				if b.Roles == 0 && !deferName {
					switch u.Form {
					case NameUse, CompositeKeyUse:
						b.Roles = RoleRead
					case CallTargetUse:
						b.Roles = RoleRead
						if g.Index.Entities[b.Target].IsType() {
							b.Roles = RoleType
						}
					}
				}
				if b.Roles != 0 && b.Roles&(RoleRead|RoleWrite) == 0 {
					continue
				}
				if g.Index.isCapture(SourceRef(path, u.Owner), b.Target) {
					if b.Roles == 0 {
						b.Roles = RoleRead
					}
					b.Roles |= RoleCapture
				}
			}
		}
	}
	return nil
}

func (x *Index) isCapture(source, destination Ref) bool {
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
