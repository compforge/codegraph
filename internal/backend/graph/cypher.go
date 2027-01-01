package graph

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/compforge/codegraph/internal/graphstore"
	"github.com/compforge/codegraph/pkg"
)

func (l *graphLevels) nodeKind(id string) (string, string) {
	if k, ok := l.symbols[id]; ok {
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

// Query runs read-only Cypher across source facts and aggregated document
// and directory dependencies. Use sourceRelationIds to recover the original facts.
// It returns detached Go values: Node, Relation, Path, scalar values,
// []any and map[string]any. Integer scalars are int64. No partial rows are
// returned when execution fails. Variable paths require explicit upper bounds.
// +rule=`Query entities must use source identities; Cypher id(n) is opaque and not portable between batches`
func (g *Graph) Query(ctx context.Context, q string, params map[string]any) ([]map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()
	index, err := g.queryIndex(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := index.engine.Query(ctx, q, params)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		for k, v := range row {
			x, err := index.project(v)
			if err != nil {
				return nil, err
			}
			row[k] = x
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return rows, nil
}

func (index *queryIndex) project(v any) (any, error) {
	switch v := v.(type) {
	case graphstore.Entity:
		if v.Handle != 0 {
			if v.Handle > uint64(len(index.edges)) {
				return nil, fmt.Errorf("unknown relationship handle %d", v.Handle)
			}
			return cloneRelation(index.relation(v.Handle)), nil
		}
		n, ok := index.graph.nodes[v.ID]
		if !ok {
			return nil, fmt.Errorf("unknown node %s", v.ID)
		}
		return cloneNode(n), nil
	case graphstore.Path:
		p := pkg.Path{}
		for _, n := range v.Nodes {
			x, err := index.project(n)
			if err != nil {
				return nil, err
			}
			p.Nodes = append(p.Nodes, x.(pkg.Node))
		}
		for _, r := range v.Relations {
			x, err := index.project(r)
			if err != nil {
				return nil, err
			}
			p.Relations = append(p.Relations, x.(pkg.Relation))
		}
		return p, nil
	case []any:
		for i, x := range v {
			p, err := index.project(x)
			if err != nil {
				return nil, err
			}
			v[i] = p
		}
		return v, nil
	case map[string]any:
		for k, x := range v {
			p, err := index.project(x)
			if err != nil {
				return nil, err
			}
			v[k] = p
		}
		return v, nil
	default:
		return v, nil
	}
}

// bases is a filterable projection. RETURN r preserves the complete evidence.
func evidenceBases(r pkg.Relation) []string {
	var bases []string
	for _, e := range r.Evidence {
		if len(bases) == 0 || bases[len(bases)-1] != e.Basis {
			bases = append(bases, e.Basis)
		}
	}
	return bases
}

func evidenceJSON(r pkg.Relation) string { b, _ := json.Marshal(r.Evidence); return string(b) }
