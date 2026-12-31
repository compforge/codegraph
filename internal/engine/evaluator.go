package engine

import (
	"context"
	"fmt"
	"slices"

	"github.com/compforge/codegraph/internal/backend/graph"
	"github.com/compforge/codegraph/internal/compiler/pipeline"
	"github.com/compforge/codegraph/internal/frontend"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/internal/scheduler"
	"github.com/compforge/codegraph/pkg/analysis"
)

// evaluator owns an append-only workset for one request. Staging can mutate
// private state; only a complete publication advances the coverage boundary.
type evaluator struct {
	session      *Session
	batch        *Batch
	schedule     *scheduler.Schedule
	callers      *callerSearch
	scanned      map[string]bool
	scanBytes    int64
	demand       ir.ImportDemand
	calleeRoot   ir.Ref
	subject      analysis.Root
	subjectID    string
	dependencies *frontend.Dependencies
	published    *graph.Graph
	incremental  ir.IncrementalState
}

func (e *evaluator) report() analysis.Report {
	r := analysis.Report{Status: analysis.Failed, Pending: e.schedule.Pending()}
	r.Snapshot = e.batch.snapshot
	if c := e.callers; c != nil {
		r.Unindexed = slices.Clone(c.paths[c.next:])
	}
	if e.published != nil {
		r.GraphReport = e.published.Report()
		r.SubjectID = e.subjectID
		r.Status = analysis.Partial
		if e.schedule.Next() == scheduler.Complete {
			r.Status = analysis.Complete
		}
	}
	return r
}

// Execute scheduler actions. Only a successful analysis commits reserved
// paths and replaces the last immutable publication.
// +link=component://docs/engine.md#按分析请求调度文档
func (e *evaluator) run(ctx context.Context, publish func(*graph.Graph, analysis.Report)) (*graph.Graph, analysis.Report, error) {
	for {
		switch e.schedule.Next() {
		case scheduler.Complete:
			return e.published, e.report(), nil
		case scheduler.Exhausted:
			return e.published, e.report(), fmt.Errorf("%w: reached document limit %d (%d pending)", ErrBuildBudget, e.batch.opts.MaxDocuments, e.schedule.Len())
		case scheduler.Scan:
			if err := e.indexCallers(ctx); err != nil {
				return e.published, e.report(), fmt.Errorf("index callers of %q: %w", e.subject.Path(), err)
			}
		case scheduler.Compile:
			batch := scheduledBatch{incremental: e.incremental, discoverImports: e.schedule.DiscoverImports()}
			next, err := e.advance(ctx, &batch)
			if err != nil {
				return e.published, e.report(), fmt.Errorf("analyze batch (%d pending): %w", e.schedule.Len(), err)
			}
			e.published = next
			e.schedule.Commit(batch.feedback)
			if e.callers != nil && e.callers.cached {
				if err := e.indexCallers(ctx); err != nil {
					return next, e.report(), err
				}
			}
			if publish != nil {
				publish(next, e.report())
			}
		}
	}
}

// Fill a batch in waves. A chain of single imports can reveal several new
// documents before the next full binding and publication.
func (e *evaluator) advance(ctx context.Context, batch *scheduledBatch) (*graph.Graph, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if e.schedule.Len() == 0 {
		return e.batch.Result(), nil
	}
	for names := e.schedule.Wave(); len(names) > 0; names = e.schedule.Wave() {
		if err := e.stage(ctx, names); err != nil {
			return nil, err
		}
		if err := e.discover(ctx, names); err != nil {
			return nil, err
		}
	}
	b := e.batch
	// +spec=Transfer the last workset to compilation. The dependency
	// resolver also borrows the document map. Keep the last publication
	// and schedule intact until the candidate succeeds.
	// +link=component://docs/resource.md#文档顺序与资源开销
	files := b.documents
	if e.schedule.FinalBatch() {
		b.documents = nil
		e.dependencies = nil
		e.incremental = ir.IncrementalState{}
	}
	batch.calleeRoot = e.calleeRoot
	g, err := b.evaluate(ctx, files, b.failures, batch)
	if err != nil {
		return nil, err
	}
	if root := e.subject; root.IsSymbol() {
		id, err := graph.SymbolAt(g, root.Path(), root.Offset(), e.subjectID)
		if err != nil {
			return nil, err
		}
		e.subjectID = id
	}
	return g, nil
}

func (e *evaluator) stage(ctx context.Context, names []string) error {
	b := e.batch
	docs := make([]Document, 0, len(names))
	total := b.sourceBytes
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		doc, err := e.readDocument(ctx, name, b.opts.MaxSourceBytes-total)
		if err != nil {
			return err
		}
		total += doc.size()
		docs = append(docs, doc)
	}
	if err := b.stageBatch(ctx, docs); err != nil {
		return err
	}
	if root := e.subject; root.IsSymbol() && slices.Contains(names, root.Path()) {
		f, ok := b.documents[root.Path()]
		if !ok {
			return fmt.Errorf("call query root %q unavailable: %s", root.Path(), b.failures[root.Path()].Message)
		}
		if e.callers != nil {
			if _, err := pipeline.CallableAt(f, root.Offset()); err != nil {
				return err
			}
		} else {
			caller, demand, err := pipeline.CalleeImports(ctx, f, root.Offset())
			if err != nil {
				return err
			}
			e.calleeRoot, e.demand = caller, demand
		}
	}
	b.sourceBytes = total
	return nil
}
