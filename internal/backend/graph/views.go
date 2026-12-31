package graph

import (
	"github.com/compforge/codegraph/internal/backend/identity"
	"github.com/compforge/codegraph/pkg"
)

// DocumentNode is a typed view of the same Node stored in Graph. Declaration
// membership and outlines come from relations, never a second object hierarchy.
type DocumentNode struct{ pkg.Node }

// Document returns a detached Document node by snapshot-relative path.
func (g *Graph) Document(path string) (DocumentNode, bool) {
	n, ok := g.Node(identity.DocumentKey(path).ID())
	if !ok || n.Kind != pkg.DocumentNodeKind {
		return DocumentNode{}, false
	}
	return DocumentNode{Node: n}, true
}

// DirectoryNode is a detached typed view of the same Directory node in Graph.
// Its existence records an ancestor of supplied material, not complete membership.
type DirectoryNode struct{ pkg.Node }

func (g *Graph) Directory(path string) (DirectoryNode, bool) {
	n, ok := g.Node(identity.DirectoryKey(path).ID())
	if !ok || n.Kind != pkg.DirectoryNodeKind {
		return DirectoryNode{}, false
	}
	return DirectoryNode{Node: n}, true
}
