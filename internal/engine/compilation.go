// Package engine coordinates snapshot admission, document scheduling, compilation
// and publication for the public CodeGraph API.
// +link=component://docs/engine.md
package engine

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/compforge/codegraph/internal/backend/emission"
	"github.com/compforge/codegraph/internal/backend/graph"
	"github.com/compforge/codegraph/internal/backend/selection"
	"github.com/compforge/codegraph/internal/collector"
	"github.com/compforge/codegraph/internal/compiler/pipeline"
	"github.com/compforge/codegraph/internal/frontend"
	"github.com/compforge/codegraph/internal/graphstore"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

// compilation coordinates one admitted snapshot. It prepares the frontend,
// hands IR and extensions to the compiler, and selects graph publication
// for Analyze. Compile and checkpoint writers stop before the backend.
// +spec=Failure or cancellation discards this attempt without changing the last Graph.
// +link=component://docs/engine.md
type compilation struct {
	snapshot    string
	opts        Options
	tags        *TagMatcher
	sources     *ir.Graph
	failures    map[string]pkg.Diagnostic
	incremental ir.IncrementalState

	edgeCapacity     int
	nodeCapacity     int
	relationCapacity int
}

// pendingAnalysis owns the graph until the shared dependency passes complete.
type pendingAnalysis struct {
	graph  *ir.Graph
	limits ir.Limits
	input  publicationInput
}

func (e *compilation) begin(ctx context.Context) (*pendingAnalysis, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sources := e.sources
	e.sources = nil
	scope := &sources.Scope
	report := analysis.GraphReport{Snapshot: e.snapshot}
	plan := pipeline.Plan(e.opts.Level)
	report.Analysis.Level = e.opts.Level
	if !plan.StructureOnly {
		files, err := applyResourceRules(ctx, scope.Files, e.opts.ResourceReferences)
		if err != nil {
			return nil, err
		}
		scope.Files = files
	}
	report.Materials.Submitted = len(scope.Files) + len(e.failures)
	report.Materials.Accepted = len(scope.Files)
	failures := map[string]pkg.Diagnostic{}
	for name, d := range e.failures {
		if p := e.opts.Admission; p != nil {
			if tag := e.tags.ExcludedBy(Document{Path: name}, p.ExcludedTags); tag != "" {
				report.Materials.Excluded++
				d.Code = "excluded_material"
				d.Message = name + " excluded by " + string(tag) + " material or ancestor tag"
				report.Diagnostics = append(report.Diagnostics, d)
				continue
			}
		}
		switch d.Code {
		case "out_of_scope", "excluded_material":
			report.Materials.Excluded++
		default:
			report.Materials.Failed++
		}
		failures[name] = d
		report.Diagnostics = append(report.Diagnostics, d)
	}
	pipeline.ObserveStage(ctx, "extraction")
	prepared, issues := frontend.Prepare(sources, plan)
	report.Documents = scope.Names
	var references int
	for _, p := range report.Documents {
		f := scope.Files[p]
		raw := len(f.Calls) + len(f.References) + len(f.TypeRelations) + len(f.ResourceReferences)
		if raw > e.opts.Resources.Analysis.RawUses-report.Analysis.RawUses {
			return nil, &BuildBudgetError{Stage: "analysis", Resource: "RawUses", Used: report.Analysis.RawUses, Adding: raw, Limit: e.opts.Resources.Analysis.RawUses}
		}
		report.Analysis.RawUses += raw
		for _, issue := range f.Issues {
			report.RecordGap(emission.ExtractionDiagnostic(f, issue))
		}
		if plan.StructureOnly {
			continue
		}
		uses := len(f.ResourceReferences)
		for range scope.Resolution.CandidateCalls(f) {
			uses++
		}
		for range scope.Resolution.CandidateTypes(f) {
			uses++
		}
		for range scope.Resolution.CandidateReferences(f, plan) {
			references++
			uses++
		}
		if uses > e.opts.Resources.Analysis.Uses-report.Analysis.Uses {
			return nil, &BuildBudgetError{Stage: "analysis", Resource: "Uses", Used: report.Analysis.Uses, Adding: uses, Limit: e.opts.Resources.Analysis.Uses}
		}
		report.Analysis.Uses += uses
	}
	limits := e.opts.Resources.Analysis
	config := pipeline.Config{
		BindingCapacity: references,
		Incremental:     e.incremental,
		EdgeCapacity:    e.edgeCapacity,
		Limits:          limits.irLimits(),
	}
	started := time.Now()
	g, err := config.Begin(ctx, prepared)
	if err != nil {
		return nil, analysisError(err, limits.Evidence)
	}
	pipeline.ObserveStage(ctx, "preparation complete")
	stats := &report.Analysis
	stats.Duration = time.Since(started)
	stats.TypeSteps, stats.FlowSteps = g.Values.Steps, g.FlowSteps
	stats.OmittedMemberReads = g.OmittedReadCount
	g.RecordFindings(issues...)
	input := e.opts.publicationInput(report)
	input.Failures, input.DocumentTags = failures, scope.DocumentTags
	return &pendingAnalysis{graph: g, limits: config.Limits, input: input}, nil
}

func (a *pendingAnalysis) snapshot(ctx context.Context) (*SemanticIR, error) {
	result, err := a.finish(ctx, pipeline.SemanticIR)
	if err != nil {
		return nil, err
	}
	view, err := result.View(ctx)
	if err != nil {
		return nil, err
	}
	return &SemanticIR{view: view, input: a.input}, nil
}

// finish consumes the pending graph. The caller chooses which completed
// tables to keep. Semantic findings acquire public owners during emission.
func (a *pendingAnalysis) finish(ctx context.Context, output pipeline.Output) (ir.Result, error) {
	g, report := a.graph, &a.input.Report
	a.graph = nil
	if err := ctx.Err(); err != nil {
		return ir.Result{}, err
	}
	if report.Analysis.Level != "" {
		started := time.Now()
		if err := pipeline.Finish(ctx, g, a.limits, output); err != nil {
			return ir.Result{}, analysisError(err, a.limits.Evidence)
		}
		stats := &report.Analysis
		stats.TypeSteps, stats.FlowSteps = g.Values.Steps, g.FlowSteps
		stats.Entities, stats.Relations, stats.Evidence = len(g.Nodes), len(g.Edges), g.EvidenceCount
		stats.Resolutions = g.ResolutionCounts()
		for _, count := range stats.Resolutions {
			if count.Status == pkg.StatusResolved {
				report.Remarks.Passed += count.Count
			}
		}
		stats.Duration += time.Since(started)
	}
	if err := ctx.Err(); err != nil {
		return ir.Result{}, err
	}
	return g.Result, nil
}

func (l AnalysisLimits) irLimits() ir.Limits {
	return ir.Limits{Entities: l.Entities, Relations: l.Relations, Evidence: l.Evidence, TypeSteps: l.TypeSteps, FlowSteps: l.FlowSteps}
}

func analysisError(err error, evidence int) error {
	var limit *ir.LimitError
	if errors.As(err, &limit) {
		return &BuildBudgetError{Stage: "analysis", Resource: limit.Resource, Used: limit.Used, Adding: limit.Adding, Limit: limit.Limit}
	}
	if errors.Is(err, ir.ErrEvidenceLimit) {
		return &BuildBudgetError{Stage: "analysis", Resource: "Evidence", Used: evidence, Adding: 1, Limit: evidence}
	}
	return err
}

func (p *publicationInput) queryOptions() graph.QueryOptions {
	return graph.QueryOptions{
		Limits:  graphstore.Limits{Rows: p.MaxResultRows, Bytes: p.MaxResultBytes, Hops: p.MaxQueryHops},
		Timeout: p.QueryTimeout,
	}
}

func (o Options) publicationInput(report analysis.GraphReport) publicationInput {
	return publicationInput{
		Report: report, Policy: o.Admission.selectionPolicy(), SelectionSteps: o.Resources.Analysis.SelectionSteps,
		MaxNodes: o.Resources.MaxNodes, MaxRelations: o.Resources.MaxRelations, MaxEvidence: o.Resources.MaxEvidence,
		QueryTimeout: o.QueryTimeout, MaxQueryHops: o.MaxQueryHops,
		MaxResultRows: o.MaxResultRows, MaxResultBytes: o.MaxResultBytes,
	}
}

// A query's public ID belongs to the same successful projection as its graph.
type publication struct {
	graph     *graph.Graph
	subjectID string
}

func (p *publicationInput) publish(ctx context.Context, view ir.EmitIndex, policy selection.Policy, opts emission.Options) (publication, error) {
	if p.Report.Analysis.Level == "" {
		g, err := graph.New(ctx, emission.Output{}, p.Report, p.queryOptions(), time.Time{})
		return publication{graph: g}, err
	}
	pipeline.ObserveStage(ctx, "emit index")
	selected := selection.New(view, policy, p.SelectionSteps)
	if err := selected.Analyze(ctx); err != nil {
		return publication{}, err
	}
	pipeline.ObserveStage(ctx, "selection")
	report := p.Report.Clone()
	report.Selection = selected.Report
	started := time.Now()
	out, err := emission.Emit(ctx, view, selected, opts, p.Failures)
	selected.Release()
	if err != nil {
		return publication{}, err
	}
	pipeline.ObserveStage(ctx, "emission")
	for _, d := range out.Diagnostics {
		report.RecordGap(d)
	}
	report.Publication.References = out.References
	report.SortFindings()
	report.Nodes, report.Relations = len(out.Nodes), out.RelationCount()
	g, err := graph.New(ctx, out, report, p.queryOptions(), started)
	return publication{graph: g, subjectID: out.SubjectID}, err
}

func (b *Batch) newCompilation(sources *ir.Graph, failures map[string]pkg.Diagnostic) *compilation {
	e := compilation{snapshot: b.snapshot, opts: b.opts, tags: b.tagMatcher, sources: sources, failures: failures}
	relations, nodes, edges := graph.Sizes(b.Result())
	e.edgeCapacity = rebuildCapacity(relations, b.opts.Resources.Analysis.Relations)
	e.nodeCapacity = rebuildCapacity(nodes, b.opts.Resources.MaxNodes)
	e.relationCapacity = rebuildCapacity(edges, b.opts.Resources.MaxRelations)
	return &e
}

// A solution exposes the current semantic graph before projection.
// +spec=Only publication consumes the emit index and builds a public graph.
// +link=component://docs/engine.md#按批次执行分析
type solution struct {
	result  ir.Result
	input   publicationInput
	options emission.Options
}

func (e *compilation) solve(ctx context.Context) (*solution, error) {
	pending, err := e.begin(ctx)
	if err != nil {
		return nil, err
	}
	return e.complete(ctx, pending)
}

func (e *compilation) complete(ctx context.Context, pending *pendingAnalysis) (*solution, error) {
	result, err := pending.finish(ctx, pipeline.SymbolGraph)
	if err != nil {
		return nil, err
	}
	opts := e.opts.emissionOptions(e.tags, pending.input.DocumentTags)
	opts.NodeCapacity, opts.RelationCapacity = e.nodeCapacity, e.relationCapacity
	return &solution{result: result, input: pending.input, options: opts}, nil
}

// Explicit batches publish each solution immediately.
func (b *Batch) evaluate(ctx context.Context, sources *ir.Graph, failures map[string]pkg.Diagnostic) (*graph.Graph, error) {
	solved, err := b.newCompilation(sources, failures).solve(ctx)
	if err != nil {
		return nil, err
	}
	out, err := solved.publish(ctx)
	return out.graph, err
}

func (s *solution) publish(ctx context.Context) (publication, error) {
	if err := collector.Collect(ctx, &s.result, s.input.Policy.Permits); err != nil {
		return publication{}, err
	}
	pipeline.ObserveStage(ctx, "collection")
	index, err := s.result.EmitIndex(ctx)
	s.result = ir.Result{} // Release solver tables before Backend selection.
	if err != nil {
		return publication{}, err
	}
	out, err := s.input.publish(ctx, index, s.input.Policy, s.options)
	if err != nil {
		return publication{}, err
	}
	if err := ctx.Err(); err != nil {
		return publication{}, err
	}
	return out, nil
}

// +spec=Only counts from the last successful publication size fresh storage.
// Leave modest room for a small addition without reserving the entire budget.
// +link=component://docs/analysis.md#构建预算
func rebuildCapacity(previous, limit int) int {
	if previous == 0 {
		return 0
	}
	return previous + min(max(1, previous/64), limit-previous)
}

func (o Options) emissionOptions(tags *TagMatcher, documents map[string][]Tag) emission.Options {
	return emission.Options{
		MaxNodes: o.Resources.MaxNodes, MaxRelations: o.Resources.MaxRelations, MaxEvidence: o.Resources.MaxEvidence,
		Language: Language, DirectoryTags: tags.DirectoryTags,
		DocumentTags: func(name string) []Tag {
			if labels, ok := documents[name]; ok {
				return slices.Clone(labels)
			}
			return tags.DocumentTags(Document{Path: name})
		},
	}
}
