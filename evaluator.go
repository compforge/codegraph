package codegraph

import (
	"context"
	"fmt"
	"slices"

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
	subjectID    string
	dependencies *frontend.Dependencies
	published    *Graph
	reaching     ir.ReachingCache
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
func (e *evaluator) run(ctx context.Context, publish func(*Graph, analysis.Report)) (*Graph, analysis.Report, error) {
	if e.schedule.MultipleBatches() && e.batch.opts.Level != analysis.O0 {
		e.reaching = make(ir.ReachingCache)
	}
	for {
		switch e.schedule.Next() {
		case scheduler.Complete:
			return e.published, e.report(), nil
		case scheduler.Exhausted:
			return e.published, e.report(), fmt.Errorf("%w: reached document limit %d (%d pending)", ErrBuildBudget, e.batch.opts.MaxDocuments, e.schedule.Len())
		case scheduler.Scan:
			if err := e.indexCallers(ctx); err != nil {
				return e.published, e.report(), fmt.Errorf("index callers of %q: %w", e.schedule.Goal().Path(), err)
			}
			if err := e.proposeCallers(ctx); err != nil {
				return e.published, e.report(), err
			}
		case scheduler.Compile:
			next, err := e.advance(ctx)
			if err != nil {
				return e.published, e.report(), fmt.Errorf("analyze batch (%d pending): %w", e.schedule.Len(), err)
			}
			e.published = next
			e.schedule.Commit(next.report.Diagnostics)
			if e.callers != nil && e.callers.cached {
				if err := e.proposeCallers(ctx); err != nil {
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
func (e *evaluator) advance(ctx context.Context) (*Graph, error) {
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
	engine := e.batch.newEngine(e.batch.documents, e.batch.failures)
	engine.reaching = e.reaching
	g, err := engine.analyze(ctx)
	if err != nil {
		return nil, err
	}
	if goal := e.schedule.Goal(); goal.Path() != "" {
		id, err := subject(g, goal, e.subjectID)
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
	if goal := e.schedule.Goal(); goal.Path() != "" && slices.Contains(names, goal.Path()) {
		f, ok := b.documents[goal.Path()]
		if !ok {
			return fmt.Errorf("call query root %q unavailable: %s", goal.Path(), b.failures[goal.Path()].Message)
		}
		if goal.Kind() == analysis.CallersGoal {
			if _, err := pipeline.CallableAt(f, goal.Offset()); err != nil {
				return err
			}
		} else {
			demand, err := pipeline.CalleeImports(ctx, f, goal.Offset())
			if err != nil {
				return err
			}
			e.demand = demand
		}
	}
	b.sourceBytes = total
	return nil
}

// The published graph owns symbol identity, including publication policy.
func subject(g *Graph, goal analysis.Goal, previous string) (string, error) {
	if _, ok := g.nodes[previous]; ok {
		return previous, nil
	}
	var id string
	for _, n := range g.nodes {
		loc := n.NameLocation
		if !n.IsSymbol() || loc == nil || loc.Path != goal.Path() || goal.Offset() < loc.StartByte || goal.Offset() >= loc.EndByte {
			continue
		}
		if id != "" {
			return "", fmt.Errorf("ambiguous published declaration at %s byte %d", goal.Path(), goal.Offset())
		}
		id = n.ID
	}
	if id == "" {
		return "", fmt.Errorf("callable at %s byte %d was not published", goal.Path(), goal.Offset())
	}
	return id, nil
}
