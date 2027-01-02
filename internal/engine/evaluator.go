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
	batches      batchPlan
	callers      *callerSearch
	calleeDemand *pipeline.CalleeDemand
	callerDemand ir.CallerDemand
	root         analysis.Root
	subject      ir.Ref
	dependencies *frontend.Dependencies
	published    publication
	incremental  ir.IncrementalState
}

// +spec=An empty scope still publishes once. A reverse scan may discover
// more candidates even when the current queue is empty.
// +link=component://docs/engine.md#按批次执行分析
func (e *evaluator) complete() bool {
	return e.published.graph != nil && e.callers == nil && e.schedule.Len() == 0
}

func (e *evaluator) report() analysis.Report {
	r := analysis.Report{Goal: e.schedule.Goal(), Status: analysis.Failed, Pending: e.schedule.Pending()}
	r.Snapshot = e.batch.snapshot
	if c := e.callers; c != nil {
		r.Unindexed = c.unindexed()
	}
	if e.published.graph != nil {
		r.GraphReport = e.published.graph.Report()
		r.SubjectID = e.published.subjectID
		r.Status = analysis.Partial
		if e.complete() {
			r.Status = analysis.Complete
		}
	} else if e.root.IsSymbol() {
		if d, ok := e.batch.failures[e.root.Path()]; ok {
			r.Diagnostics = append(r.Diagnostics, d)
		}
	}
	return r
}

// Only a successful analysis commits reserved paths and replaces the
// last immutable publication.
func (e *evaluator) run(ctx context.Context, publish func(*graph.Graph, analysis.Report)) (*graph.Graph, analysis.Report, error) {
	if scan := e.batch.sources.Scan; scan != nil {
		defer scan.Release()
	}
	for {
		if e.subject.IsDeclaration() && e.callers != nil {
			if err := e.indexCallers(ctx); err != nil {
				return e.published.graph, e.report(), fmt.Errorf("index callers of %q: %w", e.subject.Path, err)
			}
		}
		if e.complete() {
			return e.published.graph, e.report(), nil
		}
		if e.batches.remaining == 0 {
			return e.published.graph, e.report(), fmt.Errorf("%w: reached document limit %d (%d pending)", ErrBuildBudget, e.batch.opts.MaxDocuments, e.schedule.Len())
		}
		next, err := e.advance(ctx)
		if err != nil {
			return e.published.graph, e.report(), fmt.Errorf("analyze batch (%d pending): %w", e.schedule.Len(), err)
		}
		e.published = next
		added := e.schedule.Commit()
		e.batches.advance(added, e.schedule.Len())
		// Cached reverse candidates already belong in the first report.
		if e.callers != nil && e.callers.cached {
			if err := e.indexCallers(ctx); err != nil {
				return next.graph, e.report(), err
			}
		}
		if publish != nil {
			publish(next.graph, e.report())
		}
	}
}

func (e *evaluator) advance(ctx context.Context) (publication, error) {
	if err := ctx.Err(); err != nil {
		return publication{}, err
	}
	if e.schedule.Len() == 0 {
		return publication{graph: e.batch.Result()}, nil
	}
	solved, err := e.solveBatch(ctx)
	if err != nil {
		return publication{}, err
	}
	solved.options.Subject = e.subject
	next, err := solved.publish(ctx)
	if err != nil {
		return publication{}, err
	}
	if e.subject.IsDeclaration() && next.subjectID == "" {
		return publication{}, fmt.Errorf("callable at %s byte %d was not published", e.subject.Path, e.root.Offset())
	}
	return next, nil
}

// Fill a batch in waves. A chain of single imports can reveal several new
// documents before the next full binding and publication.
func (e *evaluator) solveBatch(ctx context.Context) (*solution, error) {
	staged := 0
	size := e.batches.size
	if scan := e.batch.sources.Scan; scan != nil {
		size = e.schedule.CallerBatchSize(size, e.batch.opts.MaxDocuments-scan.Len(), scan.Has)
	}
	for staged < size {
		names := e.schedule.Next(size - staged)
		if len(names) == 0 {
			break
		}
		staged += len(names)
		if err := e.stage(ctx, names); err != nil {
			return nil, err
		}
		if err := e.discover(ctx, names); err != nil {
			return nil, err
		}
		// +spec=If the document budget forces a choice between import
		// paths, use the current call evidence before reserving more files.
		// This solve neither publishes nor confirms the staged prefix.
		// +link=component://docs/engine.md#按批次执行分析
		if staged < size && e.schedule.PrioritizeCallees() && e.schedule.CompetingImports(e.batches.remaining-staged) {
			if _, err := e.solve(ctx, false); err != nil {
				return nil, fmt.Errorf("resolve competing imports: %w", err)
			}
		}
	}
	final := e.callers == nil && (staged == e.schedule.Len() || staged == e.batches.remaining)
	return e.solve(ctx, final)
}

// solve shares import gaps with the scheduler while the semantic graph
// is available. The scheduler consumes both queries synchronously.
func (e *evaluator) solve(ctx context.Context, final bool) (*solution, error) {
	b := e.batch
	sources := b.sources
	incremental := e.incremental
	// +spec=Transfer the last workset to compilation. The dependency
	// resolver also borrows the document map. Keep the last publication
	// and schedule intact until the candidate succeeds.
	// +link=component://docs/resource.md#文档顺序与资源开销
	if final {
		if sources.Scan != nil {
			sources.Scan.Release()
			sources.Scan = nil
		}
		b.sources = nil
		e.dependencies = nil
		e.incremental = ir.IncrementalState{}
	} else {
		sources = sources.ForkSources()
	}
	c := b.newCompilation(sources, b.failures)
	c.incremental = incremental
	pending, err := c.begin(ctx)
	if err != nil {
		return nil, err
	}
	var calls ir.CallQuery
	if e.schedule.PrioritizeCallees() {
		calls = pending.graph.CalleeQuery(e.subject)
	} else if e.schedule.NeedsIndex() && !final {
		calls = pending.graph.CallerQuery(pending.graph.Nodes[e.subject].Name)
	}
	solved, err := c.complete(ctx, pending)
	if err != nil {
		return nil, err
	}
	if e.schedule.DiscoverImports() {
		gaps := scheduler.ImportGaps{Modules: solved.result.MissingModules()}
		gaps.Calls = calls.MissingImports(&solved.result)
		e.schedule.Observe(gaps)
	}
	return solved, nil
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
	if root := e.root; root.IsSymbol() && slices.Contains(names, root.Path()) {
		f, ok := b.sources.Files[root.Path()]
		if !ok {
			return fmt.Errorf("call query root %q unavailable: %s", root.Path(), b.failures[root.Path()].Message)
		}
		subject, err := pipeline.CallableAt(f, root.Offset())
		if err != nil {
			return err
		}
		e.subject = subject
		if e.schedule.NeedsIndex() {
			e.callerDemand = pipeline.CallerDemand(b.sources, subject)
		}
	}
	b.sourceBytes = total
	return nil
}
