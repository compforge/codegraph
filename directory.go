package codegraph

import (
	"github.com/compforge/codegraph/internal/backend/identity"
)

// DirectoryNode is a detached typed view of the same Directory node in Graph.
// Its existence records an ancestor of supplied material, not complete membership.
type DirectoryNode struct{ Node }

func (g *Graph) Directory(path string) (DirectoryNode, bool) {
	n, ok := g.Node(DirectoryID(path))
	if !ok || n.Kind != DirectoryNodeKind {
		return DirectoryNode{}, false
	}
	return DirectoryNode{Node: n}, true
}

// DirectoryID identifies a directory by its snapshot-relative path. "." is root.
func DirectoryID(path string) string { return identity.DirectoryKey(path).ID() }
