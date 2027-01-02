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
func (g Facts) SymbolIDs() []string {
	return slices.Sorted(maps.Keys(g.levels.symbols))
}

// DocumentDependencies returns direct document dependencies in relation ID order.
// SourceRelationIDs identify the original proofs in this publication.
func (g Facts) DocumentDependencies() []pkg.Relation {
	return slices.Collect(g.Documents().dependencies())
}

// DirectoryDependencies returns direct dependencies between the immediate
// parent directories of documents, in relation ID order.
func (g Facts) DirectoryDependencies() []pkg.Relation {
	return slices.Collect(g.Directories().dependencies())
}

func (v View) dependencies() iter.Seq[pkg.Relation] {
	return func(yield func(pkg.Relation) bool) {
		var outgoing map[string]map[string][]string
		switch v.level {
		case "document":
			outgoing = v.graph.levels.documents.outgoing
		case "directory":
			outgoing = v.graph.levels.directories.outgoing
		default:
			return
		}
		type key struct{ id, source, target string }
		var keys []key
		for source, edges := range outgoing {
			if !v.accepts(source) {
				continue
			}
			for target := range edges {
				if v.accepts(target) {
					keys = append(keys, key{identity.DependencyKey{Source: source, Target: target}.ID(), source, target})
				}
			}
		}
		slices.SortFunc(keys, func(a, b key) int { return cmp.Compare(a.id, b.id) })
		for _, k := range keys {
			if !yield(dependency(k.id, k.source, k.target, outgoing[k.source][k.target], v.graph.relations)) {
				return
			}
		}
	}
}

// +spec=Native projections and Cypher share edge identity, strongest confidence and the ordered original proofs.
// +link=component://docs/backend/graph.md
func dependency(id, source, target string, proofs []string, facts emission.EdgeTable) pkg.Relation {
	r := pkg.Relation{
		ID:     id,
		Source: source, Target: target, Kind: pkg.DependsOn,
		SourceRelationIDs: slices.Clone(proofs),
	}
	slices.Sort(r.SourceRelationIDs)
	for _, id := range proofs {
		r.Confidence = r.Confidence.Stronger(facts[id].Confidence)
	}
	return r
}
