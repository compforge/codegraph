package codegraph

import (
	"context"
	"fmt"
	"slices"

	"github.com/compforge/codegraph/internal/ir"
)

// evaluator owns an append-only workset for one request. Staging can mutate
// private state; only a complete publication advances the coverage boundary.
type evaluator struct {
	session   *Session
	batch     *Batch
	pending   []string
	published *Graph
	reaching  ir.ReachingCache
}

func (e *evaluator) report() SessionReport {
	r := SessionReport{Status: AnalysisFailed, Pending: slices.Clone(e.pending)}
	r.Snapshot = e.batch.snapshot
	if e.published != nil {
		r.AnalysisReport = e.published.Report()
		r.Status = AnalysisPartial
		if len(e.pending) == 0 {
			r.Status = AnalysisComplete
		}
	}
	return r
}

// +spec=Grow the published prefix geometrically. Recheck cross-document bindings
// against the whole prefix, extracting only the newly scheduled documents.
// +link=component://docs/engine.md#按分析请求调度文档
func (e *evaluator) run(ctx context.Context, req AnalysisRequest) (*Graph, SessionReport, error) {
	remaining := e.batch.opts.MaxDocuments
	size := min(remaining, max(1, req.InitialBatchSize))
	if size < min(len(e.pending), remaining) && e.batch.opts.Level != O0 {
		e.reaching = make(ir.ReachingCache)
	}
	for {
		n := min(size, len(e.pending))
		next, err := e.advance(ctx, e.pending[:n])
		if err != nil {
			return e.published, e.report(), fmt.Errorf("analyze batch of %d documents (%d pending): %w", n, len(e.pending), err)
		}
		e.published = next
		e.pending = e.pending[n:]
		if req.OnPublish != nil {
			req.OnPublish(next, e.report())
		}
		if len(e.pending) == 0 {
			return next, e.report(), nil
		}
		remaining -= n
		if remaining == 0 {
			return next, e.report(), fmt.Errorf("%w: reached document limit %d (%d pending)", ErrBuildBudget, e.batch.opts.MaxDocuments, len(e.pending))
		}
		size = min(remaining, 2*n)
	}
}

func (e *evaluator) advance(ctx context.Context, names []string) (*Graph, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return e.batch.Result(), nil
	}
	b := e.batch
	docs := make([]Document, 0, len(names))
	total := b.sourceBytes
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		doc, err := e.session.readDocument(ctx, name, b.opts.MaxSourceBytes-total)
		if err != nil {
			return nil, err
		}
		total += doc.size()
		docs = append(docs, doc)
	}
	engine, err := b.batchEngine(ctx, docs)
	if err != nil {
		return nil, err
	}
	b.sourceBytes = total
	engine.reaching = e.reaching
	return engine.analyze(ctx)
}
