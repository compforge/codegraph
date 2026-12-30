package codegraph

import (
	"github.com/compforge/codegraph/internal/backend/graph"
	"github.com/compforge/codegraph/internal/backend/identity"
	"github.com/compforge/codegraph/pkg"
)

// Graph is a read-only snapshot with symbol, document and directory views.
type Graph = graph.Graph

type Manifest = pkg.Manifest
type DocumentNode = graph.DocumentNode
type DirectoryNode = graph.DirectoryNode
type NamespaceOptions = graph.NamespaceOptions
type NamespaceMatch = graph.NamespaceMatch

// DirectoryID identifies a directory by its snapshot-relative path. "." is root.
func DirectoryID(path string) string { return identity.DirectoryKey(path).ID() }

// DocumentID identifies a document node by its snapshot-relative logical path.
func DocumentID(name string) string { return identity.DocumentKey(name).ID() }
