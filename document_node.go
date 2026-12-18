package codegraph

import (
	"github.com/compforge/codegraph/pkg"
)

type Manifest = pkg.Manifest

// DocumentNode is a typed view of the same Node stored in Graph. Declaration
// membership and outlines come from relations, never a second object hierarchy.
type DocumentNode struct{ Node }

// Document returns a detached Document node by snapshot-relative path.
func (g *Graph) Document(path string) (DocumentNode, bool) {
	n, ok := g.Node(DocumentID(path))
	if !ok || n.Kind != DocumentNodeKind {
		return DocumentNode{}, false
	}
	return DocumentNode{Node: n}, true
}

func cloneManifest(m *Manifest) *Manifest {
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
