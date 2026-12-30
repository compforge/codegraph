package graph

import (
	"context"

	"github.com/compforge/codegraph/internal/backend/identity"
	"github.com/compforge/codegraph/pkg"
)

// Only depends_on groups multiple published relations by endpoint pair.
// The original edge table owns their locations and evidence.
type dependencyLevel[N ~string] struct {
	nodes    map[string]N
	outgoing map[string]map[string][]string
}

func newDependencyLevel[N ~string]() dependencyLevel[N] {
	return dependencyLevel[N]{nodes: make(map[string]N), outgoing: make(map[string]map[string][]string)}
}

// +spec=Derived dependencies need two distinct published endpoints.
// +case=component://document_dependencies_test.go
// +link=component://docs/backend/graph.md
func (l *dependencyLevel[N]) link(source, target string, ids ...string) {
	if source == target || l.nodes[source] == "" || l.nodes[target] == "" {
		return
	}
	if l.outgoing[source] == nil {
		l.outgoing[source] = make(map[string][]string)
	}
	l.outgoing[source][target] = append(l.outgoing[source][target], ids...)
}

type graphLevels struct {
	symbols     map[string]pkg.SymbolKind
	documents   dependencyLevel[pkg.DocumentKind]
	directories dependencyLevel[pkg.DirectoryKind]
}

// +spec=Classify a published relation from its kind and both admitted
// endpoints. Cross-level edges remain queryable without a level.
// +link=component://docs/backend/graph.md#直接关系如何形成
func (l *graphLevels) relationLevel(r pkg.Relation) string {
	switch {
	case isSymbolRelation(r.Kind) && l.symbols[r.Source] != "" && l.symbols[r.Target] != "":
		return "symbol"
	case r.Kind == pkg.LinksTo && l.documents.nodes[r.Source] != "" && l.documents.nodes[r.Target] != "":
		return "document"
	case r.Kind == pkg.LocatedIn && l.directories.nodes[r.Source] != "" && l.directories.nodes[r.Target] != "":
		return "directory"
	}
	return ""
}

func isSymbolRelation(kind pkg.RelationKind) bool {
	switch kind {
	case pkg.Uses, pkg.Calls, pkg.Reads, pkg.Writes, pkg.UsesType, pkg.Aliases, pkg.Captures, pkg.Extends, pkg.Implements, pkg.Overrides, pkg.Contains, pkg.Encloses:
		return true
	}
	return false
}

func documentKind(n pkg.Node) pkg.DocumentKind {
	switch {
	case n.Symlink != "":
		return pkg.DocumentSymlink
	case n.Gitlink != "":
		return pkg.DocumentGitlink
	default:
		return pkg.DocumentFile
	}
}

// +spec=All three levels use only admitted nodes and relations from this build. A directory edge needs published membership.
// +link=component://docs/backend/graph.md
func (g *Graph) buildLevels(ctx context.Context) error {
	l := graphLevels{
		symbols:     make(map[string]pkg.SymbolKind),
		documents:   newDependencyLevel[pkg.DocumentKind](),
		directories: newDependencyLevel[pkg.DirectoryKind](),
	}
	for id, n := range g.nodes {
		if err := ctx.Err(); err != nil {
			return err
		}
		switch n.Kind {
		case pkg.DocumentNodeKind:
			l.documents.nodes[id] = documentKind(n)
		case pkg.DirectoryNodeKind:
			l.directories.nodes[id] = pkg.DirectoryVertex
		default:
			if n.IsSymbol() {
				l.symbols[id] = pkg.SymbolKind(n.Kind)
			}
		}
	}
	for id, r := range g.relations {
		if err := ctx.Err(); err != nil {
			return err
		}
		switch r.Kind {
		case pkg.Imports:
			// Only the document's direct module resolution can prove a file
			// dependency. Item navigation and terminal names are separate facts.
			if l.documents.nodes[r.Source] == "" {
				continue
			}
			switch g.nodes[r.Target].Kind {
			case pkg.DocumentNodeKind:
				l.documents.link(r.Source, r.Target, id)
			case pkg.Module, pkg.Package:
				for _, proof := range r.Evidence {
					if proof.Location != nil {
						l.documents.link(r.Source, identity.DocumentKey(proof.Location.Path).ID(), id)
					}
				}
			}
		default:
			if !r.Kind.IsDependency() {
				continue
			}
			l.documents.link(g.documentEndpoint(r.Source), g.documentEndpoint(r.Target), id)
		}
	}
	// Only code dependencies roll up to the immediate parent directories.
	for source, edges := range l.documents.outgoing {
		parent := g.parents[source]
		for target, ids := range edges {
			if err := ctx.Err(); err != nil {
				return err
			}
			l.directories.link(parent, g.parents[target], ids...)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	g.levels = l
	return nil
}

func (g *Graph) documentEndpoint(id string) string {
	n := g.nodes[id]
	if n.Kind == pkg.DocumentNodeKind {
		return id
	}
	if n.Location != nil {
		return identity.DocumentKey(n.Location.Path).ID()
	}
	return ""
}
