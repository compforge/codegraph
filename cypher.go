package codegraph

import (
	"context"
	"fmt"
	"slices"

	"github.com/compforge/codegraph/internal/backend/emission"
	"github.com/compforge/codegraph/internal/graphstore"
)

// The engine and the identities needed to decode its derived edges are published together.
type queryIndex struct {
	*graphstore.Store
	dependencies map[string]Relation
}

func (l *graphLevels) nodeKind(id string) (string, string) {
	if k, ok := l.symbols.nodes[id]; ok {
		return "symbol", string(k)
	}
	if k, ok := l.documents.nodes[id]; ok {
		return "document", string(k)
	}
	if k, ok := l.directories.nodes[id]; ok {
		return "directory", string(k)
	}
	return "", ""
}

func (l *graphLevel[N, R]) hasDirect(r Relation) bool {
	_, ok := l.outgoing[r.Source][directEdge[R]{target: r.Target, kind: R(r.Kind)}]
	return ok
}

// Cross-level facts such as Document -> Directory remain available without a level.
func (l *graphLevels) relationLevel(r Relation) string {
	if l.symbols.hasDirect(r) {
		return "symbol"
	}
	if l.documents.hasDirect(r) {
		return "document"
	}
	if l.directories.hasDirect(r) {
		return "directory"
	}
	return ""
}

// +spec=Cypher indexes each direct dependency once per level. Its proofs are original relation IDs, never inferred paths.
// +link=component://docs/backend/graph.md
func indexDependencies[N, R ~string](ctx context.Context, index *queryIndex, level graphLevel[N, R], facts map[string]Relation, name string) error {
	for source, edges := range level.outgoing {
		for edge, proofs := range edges {
			if err := ctx.Err(); err != nil {
				return err
			}
			if RelationKind(edge.kind) != DependsOn {
				continue
			}
			ids := slices.Clone(proofs)
			slices.Sort(ids)
			r := Relation{
				ID:     "dependency:" + emission.Identity(source, DependsOn, edge.target),
				Source: source, Target: edge.target, Kind: DependsOn,
				SourceRelationIDs: ids,
			}
			var kinds []string
			for _, id := range ids {
				fact := facts[id]
				r.Confidence = r.Confidence.Stronger(fact.Confidence)
				kind := string(fact.Kind)
				if !slices.Contains(kinds, kind) {
					kinds = append(kinds, kind)
				}
			}
			slices.Sort(kinds)
			props := map[string]any{
				"id": r.ID, "kind": string(r.Kind), "source": source, "target": edge.target,
				"level": name, "confidence": string(r.Confidence), "sourceRelationIds": ids, "sourceKinds": kinds,
			}
			if err := index.AddEdge(source, edge.target, string(r.Kind), props); err != nil {
				return fmt.Errorf("index %s dependency %s -> %s: %w", name, source, edge.target, err)
			}
			index.dependencies[r.ID] = r
		}
	}
	return nil
}
