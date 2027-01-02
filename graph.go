package codegraph

import (
	"github.com/compforge/codegraph/internal/backend/graph"
	"github.com/compforge/codegraph/pkg"
)

// Graph is a read-only snapshot with symbol, document and directory views.
type Graph = graph.Graph

// GraphFacts shares just the immutable tables, independent of the report and query caches.
type GraphFacts = graph.Facts

// GraphView reads a publication at one level and optional path scope.
type GraphView = graph.View

type Manifest = pkg.Manifest
type DocumentNode = graph.DocumentNode
type DirectoryNode = graph.DirectoryNode
type NamespaceOptions = graph.NamespaceOptions
type NamespaceMatch = graph.NamespaceMatch

// DirectoryID identifies a directory by its snapshot-relative path. "." is root.
func DirectoryID(path string) string { return graph.DirectoryID(path) }

// DocumentID identifies a document node by its snapshot-relative logical path.
func DocumentID(name string) string { return graph.DocumentID(name) }
