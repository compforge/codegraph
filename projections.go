package codegraph

import (
	"cmp"
	"iter"
	"maps"
	"slices"

	"github.com/compforge/codegraph/internal/backend/emission"
)

// SymbolIDs returns the published symbol IDs in ascending order.
func (g *Graph) SymbolIDs() []string {
	return slices.Sorted(maps.Keys(g.levels.symbols.nodes))
}

// DocumentDependencies returns direct document dependencies in relation ID order.
// SourceRelationIDs identify the original proofs in this publication.
func (g *Graph) DocumentDependencies() []Relation {
	return sortedDependencies(g.levels.documents.dependencies(g.relations))
}

// DirectoryDependencies returns direct dependencies between the immediate
// parent directories of documents, in relation ID order.
func (g *Graph) DirectoryDependencies() []Relation {
	return sortedDependencies(g.levels.directories.dependencies(g.relations))
}

func sortedDependencies(edges iter.Seq[Relation]) []Relation {
	return slices.SortedFunc(edges, func(a, b Relation) int { return cmp.Compare(a.ID, b.ID) })
}

// +spec=Native projections and Cypher share edge identity, strongest confidence and the ordered original proofs.
// +link=component://docs/backend/graph.md
func (l graphLevel[N, R]) dependencies(facts map[string]Relation) iter.Seq[Relation] {
	return func(yield func(Relation) bool) {
		for source, edges := range l.outgoing {
			for edge, proofs := range edges {
				if RelationKind(edge.kind) != DependsOn {
					continue
				}
				r := Relation{
					ID:     "dependency:" + emission.Identity(source, DependsOn, edge.target),
					Source: source, Target: edge.target, Kind: DependsOn,
					SourceRelationIDs: slices.Clone(proofs),
				}
				slices.Sort(r.SourceRelationIDs)
				for _, id := range proofs {
					r.Confidence = r.Confidence.Stronger(facts[id].Confidence)
				}
				if !yield(r) {
					return
				}
			}
		}
	}
}
