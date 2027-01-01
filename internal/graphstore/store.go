// Package graphstore runs read-only Cypher against a caller-owned snapshot.
package graphstore

import (
	"context"
	"errors"
	"fmt"

	"github.com/qiankunli/GoGraph/cypher"
	"github.com/qiankunli/GoGraph/cypher/exec"
	"github.com/qiankunli/GoGraph/cypher/expr"
	"github.com/qiankunli/GoGraph/cypher/funcs"
)

var ErrBudget = errors.New("query budget exceeded")
var ErrUnsupportedQuery = cypher.ErrUnsupportedReadPlan
var ErrReadOnly = errors.New("query must be read-only")

// Entity identifies a node by source ID or an edge by its nonzero snapshot handle.
type Entity struct {
	ID     string
	Handle uint64
}
type Path struct{ Nodes, Relations []Entity }
type Limits struct {
	Rows  int
	Bytes int64
	Hops  int
}

// Engine enforces query policy on an immutable graph reader.
type Engine struct {
	hops   int
	reader *cypher.ReadOnlyEngine
}

// New expects snapshot-wide nonzero relationship handles and a string id
// property on each node. Whole properties must be detached from the source.
func New(source cypher.GraphReader, limits Limits) *Engine {
	reader := cypher.NewReadOnlyEngine(source).
		WithResultLimits(int64(limits.Rows), limits.Bytes).
		WithBufferLimits(limits.Rows, limits.Bytes)
	return &Engine{hops: limits.Hops, reader: reader}
}

// Query rejects unsupported plans and discards partial results on failure.
// +link=component://docs/backend/query.md
func (e *Engine) Query(ctx context.Context, q string, params map[string]any) ([]map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := checkQuery(q, e.hops); err != nil {
		return nil, err
	}
	bound, err := cypher.BindParams(params)
	if err != nil {
		return nil, err
	}
	result, err := e.reader.Run(ctx, q, bound)
	if err != nil {
		return nil, queryError(err)
	}
	return collect(ctx, result)
}

func collect(ctx context.Context, res *cypher.Result) ([]map[string]any, error) {
	defer res.Close()
	rows := []map[string]any{}
	for res.Next() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		row := map[string]any{}
		for k, v := range res.Record() {
			value, err := detach(v)
			if err != nil {
				return nil, err
			}
			row[k] = value
		}
		rows = append(rows, row)
	}
	if err := res.Err(); err != nil {
		return nil, queryError(err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return rows, nil
}

func queryError(err error) error {
	if errors.Is(err, cypher.ErrWriteInReadOnlyTx) {
		return fmt.Errorf("%w: %v", ErrReadOnly, err)
	}
	if errors.Is(err, cypher.ErrResultRowsExceeded) || errors.Is(err, cypher.ErrResultBytesExceeded) ||
		errors.Is(err, cypher.ErrGlobalMemoryExceeded) || errors.Is(err, exec.ErrProjectionRowTooLarge) ||
		errors.Is(err, exec.ErrVarLenCapExceeded) || errors.Is(err, funcs.ErrCollectItemsExceeded) {
		return fmt.Errorf("%w: %v", ErrBudget, err)
	}
	return err
}

func node(value expr.Value) (Entity, error) {
	id, ok := value.(expr.StringValue)
	if !ok {
		return Entity{}, errors.New("query node has no source identity")
	}
	return Entity{ID: string(id)}, nil
}

func detach(v any) (any, error) {
	switch v := v.(type) {
	case nil:
		return nil, nil
	case expr.NodeValue:
		return node(v.Properties["id"])
	case *expr.LazyNodeValue:
		return node(v.Property("id"))
	case expr.RelationshipValue:
		return Entity{Handle: v.ID}, nil
	case *expr.LazyRelationshipValue:
		return Entity{Handle: v.ID()}, nil
	case expr.PathValue:
		p := Path{}
		for _, n := range v.Nodes {
			e, err := node(n.Properties["id"])
			if err != nil {
				return nil, err
			}
			p.Nodes = append(p.Nodes, e)
		}
		for _, r := range v.Relationships {
			p.Relations = append(p.Relations, Entity{Handle: r.ID})
		}
		return p, nil
	case expr.StringValue:
		return string(v), nil
	case expr.IntegerValue:
		return int64(v), nil
	case expr.FloatValue:
		return float64(v), nil
	case expr.BoolValue:
		return bool(v), nil
	case expr.ListValue:
		out := make([]any, len(v))
		for i, x := range v {
			d, err := detach(x)
			if err != nil {
				return nil, err
			}
			out[i] = d
		}
		return out, nil
	case expr.MapValue:
		out := map[string]any{}
		for k, x := range v {
			d, err := detach(x)
			if err != nil {
				return nil, err
			}
			out[k] = d
		}
		return out, nil
	case expr.Value:
		if expr.IsNull(v) {
			return nil, nil
		}
		return nil, fmt.Errorf("unsupported query result kind %v", v.Kind())
	default:
		return nil, fmt.Errorf("unsupported query result type %T", v)
	}
}
