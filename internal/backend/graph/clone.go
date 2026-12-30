package graph

import (
	"github.com/compforge/codegraph/pkg"
)

func cloneNode(n pkg.Node) pkg.Node {
	n.Tags = append([]pkg.Tag(nil), n.Tags...)
	n.Manifest = cloneManifest(n.Manifest)
	if n.Resource != nil {
		r := *n.Resource
		n.Resource = &r
	}
	if n.Binding != nil {
		b := *n.Binding
		n.Binding = &b
	}
	if n.Location != nil {
		loc := *n.Location
		n.Location = &loc
	}
	if n.NameLocation != nil {
		loc := *n.NameLocation
		n.NameLocation = &loc
	}
	if n.SignatureLocation != nil {
		loc := *n.SignatureLocation
		n.SignatureLocation = &loc
	}
	n.Markers = append([]pkg.Marker(nil), n.Markers...)
	n.Documentation = append([]pkg.Documentation(nil), n.Documentation...)
	return n
}

// cloneRelation detaches both the proof list and optional supporting locations.
func cloneRelation(r pkg.Relation) pkg.Relation {
	r.SourceRelationIDs = append([]string(nil), r.SourceRelationIDs...)
	r.Evidence = append([]pkg.Evidence(nil), r.Evidence...)
	for i := range r.Evidence {
		if r.Evidence[i].Location != nil {
			loc := *r.Evidence[i].Location
			r.Evidence[i].Location = &loc
		}
	}
	return r
}

func cloneManifest(m *pkg.Manifest) *pkg.Manifest {
	if m == nil {
		return nil
	}
	out := *m
	if m.NameLocation != nil {
		loc := *m.NameLocation
		out.NameLocation = &loc
	}
	if m.VersionLocation != nil {
		loc := *m.VersionLocation
		out.VersionLocation = &loc
	}
	return &out
}
