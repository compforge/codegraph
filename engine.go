package codegraph

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/compforge/codegraph/internal/backend/emission"
	"github.com/compforge/codegraph/internal/backend/selection"
	"github.com/compforge/codegraph/internal/compiler/pipeline"
	"github.com/compforge/codegraph/internal/frontend"
	"github.com/compforge/codegraph/internal/ir"
)

// engine coordinates one admitted snapshot. It prepares the frontend,
// hands IR and extensions to the compiler, and selects graph publication
// for Build. Compile and checkpoint writers stop before the backend.
// +spec=Failure or cancellation discards this attempt without changing the last Graph.
// +link=component://docs/engine.md
type engine struct {
	snapshot    string
	opts        Options
	resolution  ir.ResolutionContext
	tags        *TagMatcher
	files       map[string]ir.Facts
	failures    map[string]Diagnostic
	diagnostics []Diagnostic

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

func (e *engine) begin(ctx context.Context) (*pendingAnalysis, error) {
	report := BuildReport{Snapshot: e.snapshot, Documents: sortedFiles(e.files), Diagnostics: e.diagnostics}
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
	failures := map[string]Diagnostic{}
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
	scope := ir.NewBuildScope(e.files)
	scope.Resolution = e.resolution.WithGoModule(e.opts.ModulePath)
	scope.DocumentTags = make(map[string][]Tag, len(scope.Files))
	prepared, issues := frontend.Prepare(scope, plan)
	scope = prepared.Scope
	e.files = nil
	e.resolution = ir.ResolutionContext{}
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
			uses++
		}
		if uses > e.opts.Resources.Analysis.Uses-report.Analysis.Uses {
			return nil, &BuildBudgetError{Stage: "analysis", Resource: "Uses", Used: report.Analysis.Uses, Adding: uses, Limit: e.opts.Resources.Analysis.Uses}
		}
		report.Analysis.Uses += uses
	}
	limits := e.opts.Resources.Analysis
	config := pipeline.Config{
		EdgeCapacity: e.edgeCapacity,
		Limits:       limits.irLimits(),
	}
	started := time.Now()
	g, err := config.Begin(ctx, prepared)
	if err != nil {
		return nil, analysisError(err, limits.Evidence)
	}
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

// Compile and ResumeSemanticIR return long-lived results. Build publishes
// immediately and borrows only completed result tables for that operation.
func (a *pendingAnalysis) snapshot(ctx context.Context) (*SemanticIR, error) {
	s, err := a.finish(ctx)
	if err != nil {
		return nil, err
	}
	s.view, err = s.view.Retain(ctx)
	if err != nil {
		return nil, err
	}
	return s, nil
}

func (a *pendingAnalysis) finish(ctx context.Context) (*SemanticIR, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	g, report := a.graph, &a.input.Report
	if report.Analysis.Level != "" {
		started := time.Now()
		if err := pipeline.Finish(ctx, g, a.limits); err != nil {
			return nil, analysisError(err, a.limits.Evidence)
		}
		stats := &report.Analysis
		stats.TypeSteps, stats.FlowSteps = g.Values.Steps, g.FlowSteps
		stats.Entities, stats.Relations, stats.Evidence = len(g.Index.Entities), len(g.Index.Edges), g.Index.EvidenceCount
		stats.Resolutions = g.ResolutionCounts()
		for _, count := range stats.Resolutions {
			if count.Status == StatusResolved {
				report.Remarks.Passed += count.Count
			}
		}
		stats.Duration += time.Since(started)
		for _, gap := range g.Gaps {
			report.RecordGap(emission.GapDiagnostic(g.Index.Files[gap.Path], gap))
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &SemanticIR{view: g.View(), input: a.input}, nil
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

func (o Options) publicationInput(report BuildReport) publicationInput {
	return publicationInput{
		Report: report, Policy: o.Admission.selectionPolicy(), SelectionSteps: o.Resources.Analysis.SelectionSteps,
		MaxNodes: o.Resources.MaxNodes, MaxRelations: o.Resources.MaxRelations, MaxEvidence: o.Resources.MaxEvidence,
		QueryTimeout: o.QueryTimeout, MaxQueryHops: o.MaxQueryHops,
		MaxResultRows: o.MaxResultRows, MaxResultBytes: o.MaxResultBytes,
	}
}

func (s *SemanticIR) publish(ctx context.Context, policy selection.Policy, opts emission.Options) (*Graph, error) {
	query := Options{
		QueryTimeout: s.input.QueryTimeout, MaxQueryHops: s.input.MaxQueryHops,
		MaxResultRows: s.input.MaxResultRows, MaxResultBytes: s.input.MaxResultBytes,
	}
	if s.input.Report.Analysis.Level == "" {
		return newGraph(ctx, s.input.Report.Snapshot, query, emission.Output{}, s.input.Report)
	}
	selected := selection.New(s.view, policy, s.input.SelectionSteps)
	if err := selected.Analyze(ctx); err != nil {
		return nil, err
	}
	report := cloneReport(s.input.Report)
	report.Selection = selected.Report
	started := time.Now()
	out, err := emission.Emit(ctx, s.view, selected, opts, s.input.Failures)
	selected.Release()
	if err != nil {
		return nil, err
	}
	report.Diagnostics = append(report.Diagnostics, out.Diagnostics...)
	report.Publication.References = out.References
	report.SortFindings()
	report.Nodes, report.Relations = len(out.Nodes), out.RelationCount()
	g, err := newGraph(ctx, report.Snapshot, query, out, report)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	g.report.Publication.Duration = time.Since(started)
	return g, nil
}

func (b *Builder) newEngine(files map[string]ir.Facts, failures map[string]Diagnostic) *engine {
	files, excluded := b.admittedFiles(files)
	e := engine{snapshot: b.snapshot, opts: b.opts, resolution: b.resolution, tags: b.tagMatcher, files: files, failures: failures, diagnostics: excluded}
	published := b.Result()
	previous := &published.report
	e.edgeCapacity = rebuildCapacity(previous.Analysis.Relations, b.opts.Resources.Analysis.Relations)
	e.nodeCapacity = rebuildCapacity(previous.Nodes, b.opts.Resources.MaxNodes)
	e.relationCapacity = rebuildCapacity(len(published.relations), b.opts.Resources.MaxRelations)
	return &e
}

func (e *engine) build(ctx context.Context) (*Graph, error) {
	pending, err := e.begin(ctx)
	if err != nil {
		return nil, err
	}
	compiled, err := pending.finish(ctx)
	if err != nil {
		return nil, err
	}
	opts := e.opts.emissionOptions(e.tags, compiled.input.DocumentTags)
	opts.NodeCapacity, opts.RelationCapacity = e.nodeCapacity, e.relationCapacity
	return compiled.publish(ctx, compiled.input.Policy, opts)
}

// +spec=Only counts from the last successful publication size fresh storage.
// Leave modest room for a small addition without reserving the entire budget.
// +link=component://docs/build.md#构建预算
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
