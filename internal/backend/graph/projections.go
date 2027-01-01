package graph

import (
	"cmp"
	"iter"
	"maps"
	"slices"

	"github.com/compforge/codegraph/internal/backend/emission"
	"github.com/compforge/codegraph/internal/backend/identity"
	"github.com/compforge/codegraph/pkg"
)

// SymbolIDs returns the published symbol IDs in ascending order.
func (g *Graph) SymbolIDs() []string {
	return slices.Sorted(maps.Keys(g.levels.symbols))
}

// DocumentDependencies returns direct document dependencies in relation ID order.
// SourceRelationIDs identify the original proofs in this publication.
func (g *Graph) DocumentDependencies() []pkg.Relation {
	return sortedDependencies(g.levels.documents.dependencies(g.relations))
}

// DirectoryDependencies returns direct dependencies between the immediate
// parent directories of documents, in relation ID order.
func (g *Graph) DirectoryDependencies() []pkg.Relation {
	return sortedDependencies(g.levels.directories.dependencies(g.relations))
}

func sortedDependencies(edges iter.Seq[pkg.Relation]) []pkg.Relation {
	return slices.SortedFunc(edges, func(a, b pkg.Relation) int { return cmp.Compare(a.ID, b.ID) })
}

// +spec=Native projections and Cypher share edge identity, strongest confidence and the ordered original proofs.
// +link=component://docs/backend/graph.md
func (l dependencyLevel[N]) dependencies(facts emission.EdgeTable) iter.Seq[pkg.Relation] {
	return func(yield func(pkg.Relation) bool) {
		for source, edges := range l.outgoing {
			for target, proofs := range edges {
				if !yield(dependency(source, target, proofs, facts)) {
					return
				}
			}
		}
	}
}

func dependency(source, target string, proofs []string, facts emission.EdgeTable) pkg.Relation {
	r := pkg.Relation{
		ID:     identity.DependencyKey{Source: source, Target: target}.ID(),
		Source: source, Target: target, Kind: pkg.DependsOn,
		SourceRelationIDs: slices.Clone(proofs),
	}
	slices.Sort(r.SourceRelationIDs)
	for _, id := range proofs {
		r.Confidence = r.Confidence.Stronger(facts[id].Confidence)
	}
	return r
}
