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
	"github.com/compforge/codegraph/internal/compiler/pipeline"
	"github.com/compforge/codegraph/internal/frontend"
	"github.com/compforge/codegraph/internal/graphstore"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/internal/scheduler"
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
	resolution  ir.ResolutionContext
	tags        *TagMatcher
	files       map[string]ir.Facts
	failures    map[string]pkg.Diagnostic
	diagnostics []pkg.Diagnostic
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
	report := analysis.GraphReport{Snapshot: e.snapshot, Documents: sortedFiles(e.files), Diagnostics: e.diagnostics}
	plan := pipeline.Plan(e.opts.Level)
	report.Analysis.Level = e.opts.Level
	if !plan.StructureOnly {
		files, err := applyResourceRules(ctx, e.files, e.opts.ResourceReferences)
		if err != nil {
			return nil, err
		}
		e.files = files
	}
	report.Materials.Submitted = len(e.files) + len(e.failures) + len(e.diagnostics)
	report.Materials.Accepted = len(e.files)
	report.Materials.Excluded = len(e.diagnostics)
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
	scope := ir.NewAnalysisScope(e.files)
	scope.Resolution = e.resolution.WithGoModule(e.opts.ModulePath)
	scope.DocumentTags = make(map[string][]Tag, len(scope.Files))
	pipeline.ObserveStage(ctx, "extraction")
	prepared, issues := frontend.Prepare(scope, plan)
	scope = prepared.Scope
	e.files = nil
	e.resolution = ir.ResolutionContext{}
	var references int
	for _, p := range report.Documents {
		f := scope.Files[p]
		scope.DocumentTags[p] = e.tags.DocumentTags(Document{Path: p, Content: f.Source, Gitlink: f.Gitlink, Symlink: f.Symlink})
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
	for _, i := range issues {
		report.RecordGap(emission.GapDiagnostic(scope.Files[i.Path], i))
	}
	input := e.opts.publicationInput(report)
	input.Failures, input.DocumentTags = failures, scope.DocumentTags
	return &pendingAnalysis{graph: g, limits: config.Limits, input: input}, nil
}

func (a *pendingAnalysis) snapshot(ctx context.Context) (*SemanticIR, error) {
	result, err := a.finish(ctx)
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
// tables to keep after all diagnostics and resolution counts are recorded.
func (a *pendingAnalysis) finish(ctx context.Context) (ir.Result, error) {
	g, report := a.graph, &a.input.Report
	a.graph = nil
	if err := ctx.Err(); err != nil {
		return ir.Result{}, err
	}
	if report.Analysis.Level != "" {
		started := time.Now()
		if err := pipeline.Finish(ctx, g, a.limits); err != nil {
			return ir.Result{}, analysisError(err, a.limits.Evidence)
		}
		stats := &report.Analysis
		stats.TypeSteps, stats.FlowSteps = g.Values.Steps, g.FlowSteps
		stats.Entities, stats.Relations, stats.Evidence = len(g.Index.Nodes), len(g.Index.Edges), g.Index.EvidenceCount
		stats.Resolutions = g.ResolutionCounts()
		for _, count := range stats.Resolutions {
			if count.Status == pkg.StatusResolved {
				report.Remarks.Passed += count.Count
			}
		}
		stats.Duration += time.Since(started)
		for gap := range g.Findings() {
			report.RecordGap(emission.GapDiagnostic(g.Index.Files[gap.Path], gap))
		}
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

func (p *publicationInput) publish(ctx context.Context, view ir.EmitIndex, policy selection.Policy, opts emission.Options) (*graph.Graph, error) {
	if p.Report.Analysis.Level == "" {
		return graph.New(ctx, emission.Output{}, p.Report, p.queryOptions(), time.Time{})
	}
	pipeline.ObserveStage(ctx, "emit index")
	selected := selection.New(view, policy, p.SelectionSteps)
	if err := selected.Analyze(ctx); err != nil {
		return nil, err
	}
	pipeline.ObserveStage(ctx, "selection")
	report := p.Report.Clone()
	report.Selection = selected.Report
	started := time.Now()
	out, err := emission.Emit(ctx, view, selected, opts, p.Failures)
	selected.Release()
	if err != nil {
		return nil, err
	}
	pipeline.ObserveStage(ctx, "emission")
	report.Diagnostics = append(report.Diagnostics, out.Diagnostics...)
	report.Publication.References = out.References
	report.SortFindings()
	report.Nodes, report.Relations = len(out.Nodes), out.RelationCount()
	return graph.New(ctx, out, report, p.queryOptions(), started)
}

func (b *Batch) newCompilation(files map[string]ir.Facts, failures map[string]pkg.Diagnostic) *compilation {
	files, excluded := b.admittedFiles(files)
	e := compilation{snapshot: b.snapshot, opts: b.opts, resolution: b.resolution, tags: b.tagMatcher, files: files, failures: failures, diagnostics: excluded}
	relations, nodes, edges := graph.Sizes(b.Result())
	e.edgeCapacity = rebuildCapacity(relations, b.opts.Resources.Analysis.Relations)
	e.nodeCapacity = rebuildCapacity(nodes, b.opts.Resources.MaxNodes)
	e.relationCapacity = rebuildCapacity(edges, b.opts.Resources.MaxRelations)
	return &e
}

// A scheduled batch can borrow earlier solutions and collect fresh
// feedback. Explicit batches need neither.
type scheduledBatch struct {
	incremental     ir.IncrementalState
	discoverImports bool
	calleeRoot      ir.Ref
	feedback        scheduler.Feedback
}

// Keep only import positions for the selected calls across publication.
// Holding the callee iterator until Commit would retain the entire IR.
// +link=component://docs/scheduler.md#按声明查找直接调用
func (batch *scheduledBatch) collectFeedback(result *ir.Result) {
	batch.feedback.MissingModules = result.MissingModules()
	if !batch.calleeRoot.IsDeclaration() {
		return
	}
	for path, start := range result.MissingCalleeImports(batch.calleeRoot) {
		if batch.feedback.CalleeImports == nil {
			batch.feedback.CalleeImports = make(map[scheduler.Site]bool)
		}
		batch.feedback.CalleeImports[scheduler.Site{Path: path, Start: start}] = true
	}
}

// evaluate builds one candidate publication from the current workset. Only
// the caller may commit it, along with its material or scheduler progress.
// +spec=Explicit batches and scheduled waves use the same compilation and publication boundary.
// +link=component://docs/engine.md
func (b *Batch) evaluate(ctx context.Context, files map[string]ir.Facts, failures map[string]pkg.Diagnostic, batch *scheduledBatch) (*graph.Graph, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	e := b.newCompilation(files, failures)
	if batch != nil {
		e.incremental = batch.incremental
	}
	pending, err := e.begin(ctx)
	if err != nil {
		return nil, err
	}
	result, err := pending.finish(ctx)
	if err != nil {
		return nil, err
	}
	if batch != nil && batch.discoverImports {
		batch.collectFeedback(&result)
	}
	opts := e.opts.emissionOptions(e.tags, pending.input.DocumentTags)
	opts.NodeCapacity, opts.RelationCapacity = e.nodeCapacity, e.relationCapacity
	index, err := result.EmitIndex(ctx)
	if err != nil {
		return nil, err
	}
	g, err := pending.input.publish(ctx, index, pending.input.Policy, opts)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return g, nil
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
