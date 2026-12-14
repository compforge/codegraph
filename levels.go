package codegraph

import "context"

// A level stores one entry per directed edge and kind. Its proofs are IDs
// in the same publication. Relation locations and Evidence stay in Graph.
type graphLevel[N, R ~string] struct {
	nodes      map[string]N
	outgoing   map[string]map[directEdge[R]][]string
	incoming   map[string][]string
	dependency R
	level      projectionLevel
}

type directEdge[R ~string] struct {
	target string
	kind   R
}

func newLevel[N, R ~string](level projectionLevel, dependency R) graphLevel[N, R] {
	return graphLevel[N, R]{
		nodes: make(map[string]N), outgoing: make(map[string]map[directEdge[R]][]string),
		incoming: make(map[string][]string), dependency: dependency, level: level,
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
	l.incoming[target] = append(l.incoming[target], id)
}

type graphLevels struct {
	symbols     graphLevel[SymbolKind, SymbolRelationKind]
	documents   graphLevel[DocumentKind, DocumentRelationKind]
	directories graphLevel[DirectoryKind, DirectoryRelationKind]
	// Only original dependencies can extend a path across an unselected symbol.
	dependencies map[string][]string
	dependents   map[string][]string
	parent       map[string]string
}

type projectionLevel uint8

const (
	symbolLevel projectionLevel = iota
	documentLevel
	directoryLevel
)

func (level projectionLevel) accepts(kind RelationKind) bool {
	switch level {
	case symbolLevel:
		switch kind {
		case Calls, Reads, Writes, UsesType, Captures, Extends, Implements, Overrides, Contains, Encloses:
			return true
		}
		return false
	case documentLevel:
		return kind == LinksTo || kind.IsDependency()
	case directoryLevel:
		return kind == InDirectory || kind.IsDependency()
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
// +link=component://docs/graph.md
func (g *Graph) buildLevels(ctx context.Context) error {
	l := graphLevels{
		symbols:      newLevel[SymbolKind](symbolLevel, SymbolDependsOn),
		documents:    newLevel[DocumentKind](documentLevel, DocumentDependsOn),
		directories:  newLevel[DirectoryKind](directoryLevel, DirectoryDependsOn),
		dependencies: make(map[string][]string),
		dependents:   make(map[string][]string),
		parent:       make(map[string]string),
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
			if isSymbol(n) {
				l.symbols.nodes[id] = SymbolKind(n.Kind)
			}
		}
	}
	for id, r := range g.relations {
		if err := ctx.Err(); err != nil {
			return err
		}
		switch r.Kind {
		case InDirectory:
			l.parent[r.Source] = r.Target
			l.directories.link(r.Source, r.Target, DirectoryInDirectory, id)
		case LinksTo:
			l.documents.link(r.Source, r.Target, DocumentLinksTo, id)
		default:
			if symbolLevel.accepts(r.Kind) {
				l.symbols.link(r.Source, r.Target, SymbolRelationKind(r.Kind), id)
			}
			if !r.Kind.IsDependency() {
				continue
			}
			l.dependencies[r.Source] = append(l.dependencies[r.Source], id)
			l.dependents[r.Target] = append(l.dependents[r.Target], id)
			a, b := g.documentEndpoint(r.Source), g.documentEndpoint(r.Target)
			if a != b {
				l.documents.link(a, b, DocumentDependsOn, id)
			}
		}
	}
	// Aggregate after all memberships are known. Only code dependencies roll
	// up; a symlink is a material reference, not a directory dependency.
	for source, edges := range l.documents.outgoing {
		a := l.parent[source]
		for edge, ids := range edges {
			if err := ctx.Err(); err != nil {
				return err
			}
			b := l.parent[edge.target]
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
