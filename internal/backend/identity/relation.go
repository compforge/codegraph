package identity

import (
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/identity"
)

// RelationKey distinguishes separate uses of the same target.
type RelationKey struct {
	Source, Target string
	Kind           pkg.RelationKind
	Path           string
	Start, End     int
}

func (k RelationKey) ID() string {
	e := identity.NewEncoder("relation")
	e = e.AppendString(k.Source)
	e = e.AppendString(k.Target)
	e = e.AppendString(string(k.Kind))
	e = e.AppendString(k.Path)
	e = e.AppendInt(k.Start)
	e = e.AppendInt(k.End)
	return e.Sum("")
}

// ContainmentKey identifies a physical located_in edge by its endpoints.
type ContainmentKey struct{ Child, Parent string }

func (k ContainmentKey) ID() string {
	e := identity.NewEncoder("located_in")
	e = e.AppendString(k.Child)
	e = e.AppendString(k.Parent)
	return e.Sum("")
}

// DependencyKey groups proofs of the same directed document or directory pair.
type DependencyKey struct{ Source, Target string }

func (k DependencyKey) ID() string {
	e := identity.NewEncoder("depends_on")
	e = e.AppendString(k.Source)
	e = e.AppendString(k.Target)
	return e.Sum("dependency:")
}
