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
	dependencies    map[string]Relation
	locationSources map[string]string // located_in ID to child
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

func indexDependencies[N, R ~string](ctx context.Context, index *queryIndex, level graphLevel[N, R], facts emission.EdgeTable, name string) error {
	for r := range level.dependencies(facts) {
		if err := ctx.Err(); err != nil {
			return err
		}
		var kinds []string
		for _, id := range r.SourceRelationIDs {
			kind := string(facts[id].Kind)
			if !slices.Contains(kinds, kind) {
				kinds = append(kinds, kind)
			}
		}
		slices.Sort(kinds)
		props := map[string]any{
			"id": r.ID, "kind": string(r.Kind), "source": r.Source, "target": r.Target,
			"level": name, "confidence": string(r.Confidence), "sourceRelationIds": r.SourceRelationIDs, "sourceKinds": kinds,
		}
		if err := index.AddEdge(r.Source, r.Target, string(r.Kind), props); err != nil {
			return fmt.Errorf("index %s dependency %s -> %s: %w", name, r.Source, r.Target, err)
		}
		index.dependencies[r.ID] = r
	}
	return nil
}
