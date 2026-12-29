package emission

import "github.com/compforge/codegraph/pkg"

// Edge stores one published occurrence. The table key owns its ID and only
// aggregated dependencies need SourceRelationIDs. Locations and evidence
// are immutable until the public API returns a detached copy.
// +link=component://docs/resource.md#关系存储
type Edge struct {
	Source, Target string
	Kind           pkg.RelationKind
	Confidence     pkg.Confidence
	Evidence       []pkg.Evidence
	Location       *pkg.Location
}

type EdgeTable map[string]*Edge

// Relation borrows the evidence of an edge under its public identity.
func (e *Edge) Relation(id string) pkg.Relation {
	r := pkg.Relation{ID: id, Source: e.Source, Target: e.Target, Kind: e.Kind, Confidence: e.Confidence, Evidence: e.Evidence}
	if e.Location != nil {
		r.Location = *e.Location
	}
	return r
}

// An occurrence often has the same span as a source-use node or a target
// declaration. Reuse only an exact match, including the file and coordinates.
func edgeLocation(loc pkg.Location, source, target *pkg.Location) *pkg.Location {
	switch {
	case loc == (pkg.Location{}):
		return nil
	case source != nil && *source == loc:
		return source
	case target != nil && *target == loc:
		return target
	default:
		own := loc
		return &own
	}
}
