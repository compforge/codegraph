package extension

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// MemberResolver contributes proofs during inference, before reference
// binding. The adapter declares whether it can use intermediate selectors
// in this component. The compiler decides which selectors are necessary.
// +link=component://docs/extension/README.md
type MemberResolver struct {
	NeedsOperands func(pkg.Component) bool
	Resolve       func(context.Context, *ir.Graph, MemberQuery, int) error
}

// MemberQuery describes missing proofs for one component. Paths are its
// owned documents. Imported declarations may come from the wider build.
// A resolver can also contribute method contracts and names in the same
// batch, even when all member selections are already known.
type MemberQuery struct {
	Component    pkg.Component
	Paths        []string
	Sources      []string // All documents in this language unit.
	Sites        []pkg.MemberSite
	PropertyUses map[pkg.MemberSite]pkg.RelationKind
}
