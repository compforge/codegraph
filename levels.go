package codegraph

import "context"

// A level stores one entry per directed edge and kind. Its proofs are IDs
// in the same publication. Relation locations and Evidence stay in Graph.
type graphLevel[N, R ~string] struct {
	nodes    map[string]N
	outgoing map[string]map[directEdge[R]][]string
}

type directEdge[R ~string] struct {
	target string
	kind   R
}

func newLevel[N, R ~string]() graphLevel[N, R] {
	return graphLevel[N, R]{
		nodes: make(map[string]N), outgoing: make(map[string]map[directEdge[R]][]string),
	}
}

func (l *graphLevel[N, R]) link(source, target string, kind R, id string) {
	if l.nodes[source] == "" || l.nodes[target] == "" {
		return
	}
	if l.outgoing[source] == nil {
		l.outgoing[source] = make(map[directEdge[R]][]string)
	}
	edge := directEdge[R]{target, kind}
	l.outgoing[source][edge] = append(l.outgoing[source][edge], id)
}

type graphLevels struct {
	symbols     graphLevel[SymbolKind, SymbolRelationKind]
	documents   graphLevel[DocumentKind, DocumentRelationKind]
	directories graphLevel[DirectoryKind, DirectoryRelationKind]
}

// +spec=Document dependencies preserve the original proof and exclude self edges.
// +case=component://document_dependencies_test.go
// +link=component://docs/backend/graph.md
func (l *graphLevels) documentDependency(source, target, id string) {
	if source != target {
		l.documents.link(source, target, DocumentDependsOn, id)
	}
}

func isSymbolRelation(kind RelationKind) bool {
	switch kind {
	case Uses, Calls, Reads, Writes, UsesType, Captures, Extends, Implements, Overrides, Contains, Encloses:
		return true
	}
	return false
}

func documentKind(n Node) DocumentKind {
	switch {
	case n.Symlink != "":
		return DocumentSymlink
	case n.Gitlink != "":
		return DocumentGitlink
	default:
		return DocumentFile
	}
}

// +spec=All three levels use only admitted nodes and relations from this build. A directory edge needs published membership.
// +link=component://docs/backend/graph.md
func (g *Graph) buildLevels(ctx context.Context) error {
	parent := make(map[string]string)
	l := graphLevels{
		symbols:     newLevel[SymbolKind, SymbolRelationKind](),
		documents:   newLevel[DocumentKind, DocumentRelationKind](),
		directories: newLevel[DirectoryKind, DirectoryRelationKind](),
	}
	for id, n := range g.nodes {
		if err := ctx.Err(); err != nil {
			return err
		}
		switch n.Kind {
		case DocumentNodeKind:
			l.documents.nodes[id] = documentKind(n)
		case DirectoryNodeKind:
			l.directories.nodes[id] = DirectoryVertex
		default:
			if n.IsSymbol() {
				l.symbols.nodes[id] = SymbolKind(n.Kind)
			}
		}
	}
	for id, r := range g.relations {
		if err := ctx.Err(); err != nil {
			return err
		}
		switch r.Kind {
		case LocatedIn:
			// Symbol placement already has a source location. Only document
			// parents are needed to aggregate file dependencies.
			if l.documents.nodes[r.Source] != "" {
				parent[r.Source] = r.Target
			} else if l.directories.nodes[r.Source] != "" {
				l.directories.link(r.Source, r.Target, DirectoryLocatedIn, id)
			}
		case Imports:
			// Only the document's direct module resolution can prove a file
			// dependency. Item navigation and terminal names are separate facts.
			if l.documents.nodes[r.Source] == "" {
				continue
			}
			switch g.nodes[r.Target].Kind {
			case DocumentNodeKind:
				l.documentDependency(r.Source, r.Target, id)
			case Module, Package:
				for _, proof := range r.Evidence {
					if proof.Location != nil {
						l.documentDependency(r.Source, DocumentID(proof.Location.Path), id)
					}
				}
			}
		case LinksTo:
			l.documents.link(r.Source, r.Target, DocumentLinksTo, id)
		default:
			if isSymbolRelation(r.Kind) {
				l.symbols.link(r.Source, r.Target, SymbolRelationKind(r.Kind), id)
			}
			if !r.Kind.IsDependency() {
				continue
			}
			l.documentDependency(g.documentEndpoint(r.Source), g.documentEndpoint(r.Target), id)
		}
	}
	// Aggregate after all memberships are known. Only code dependencies roll
	// up; a symlink is a material reference, not a directory dependency.
	for source, edges := range l.documents.outgoing {
		a := parent[source]
		for edge, ids := range edges {
			if err := ctx.Err(); err != nil {
				return err
			}
			b := parent[edge.target]
			if edge.kind == DocumentDependsOn && a != b {
				for _, id := range ids {
					l.directories.link(a, b, DirectoryDependsOn, id)
				}
			}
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
	if n.Kind == DocumentNodeKind {
		return id
	}
	if n.Location != nil {
		return DocumentID(n.Location.Path)
	}
	return ""
}
