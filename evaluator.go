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
	schedule  *scheduler
	published *Graph
	reaching  ir.ReachingCache
}

func (e *evaluator) report() SessionReport {
	r := SessionReport{Status: AnalysisFailed, Pending: slices.Clone(e.schedule.pending)}
	r.Snapshot = e.batch.snapshot
	if e.published != nil {
		r.AnalysisReport = e.published.Report()
		r.Status = AnalysisPartial
		if len(e.schedule.pending) == 0 {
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
	if (req.FollowImports || size < min(len(e.schedule.pending), remaining)) && e.batch.opts.Level != O0 {
		e.reaching = make(ir.ReachingCache)
	}
	for {
		next, err := e.advance(ctx, size)
		if err != nil {
			return e.published, e.report(), fmt.Errorf("analyze batch (%d pending): %w", len(e.schedule.pending), err)
		}
		e.published = next
		n := e.schedule.commit(next.report.Diagnostics)
		if req.OnPublish != nil {
			req.OnPublish(next, e.report())
		}
		if len(e.schedule.pending) == 0 {
			return next, e.report(), nil
		}
		remaining -= n
		if remaining == 0 {
			return next, e.report(), fmt.Errorf("%w: reached document limit %d (%d pending)", ErrBuildBudget, e.batch.opts.MaxDocuments, len(e.schedule.pending))
		}
		size = min(remaining, 2*n)
	}
}

// Fill a batch in waves. A chain of single imports can reveal several new
// documents before the next full binding and publication.
func (e *evaluator) advance(ctx context.Context, size int) (*Graph, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(e.schedule.pending) == 0 {
		return e.batch.Result(), nil
	}
	for names := e.schedule.next(size); len(names) > 0; names = e.schedule.next(size) {
		if err := e.stage(ctx, names); err != nil {
			return nil, err
		}
		if err := e.schedule.discover(ctx, e.batch.documents, names); err != nil {
			return nil, err
		}
	}
	engine := e.batch.newEngine(e.batch.documents, e.batch.failures)
	engine.reaching = e.reaching
	return engine.analyze(ctx)
}

func (e *evaluator) stage(ctx context.Context, names []string) error {
	b := e.batch
	docs := make([]Document, 0, len(names))
	total := b.sourceBytes
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		doc, err := e.session.readDocument(ctx, name, b.opts.MaxSourceBytes-total)
		if err != nil {
			return err
		}
		total += doc.size()
		docs = append(docs, doc)
	}
	if err := b.stageBatch(ctx, docs); err != nil {
		return err
	}
	b.sourceBytes = total
	return nil
}
