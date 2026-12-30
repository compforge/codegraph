package graph

import (
	"fmt"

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

// SymbolAt locates a declaration by its name span, reusing its ID across publications.
func SymbolAt(g *Graph, path string, offset int, previous string) (string, error) {
	if _, ok := g.nodes[previous]; ok {
		return previous, nil
	}
	var id string
	for _, n := range g.nodes {
		loc := n.NameLocation
		if !n.IsSymbol() || loc == nil || loc.Path != path || offset < loc.StartByte || offset >= loc.EndByte {
			continue
		}
		if id != "" {
			return "", fmt.Errorf("ambiguous published declaration at %s byte %d", path, offset)
		}
		id = n.ID
	}
	if id == "" {
		return "", fmt.Errorf("callable at %s byte %d was not published", path, offset)
	}
	return id, nil
}
