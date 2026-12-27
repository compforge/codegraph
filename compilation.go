package codegraph

import (
	"context"
	"errors"
	"slices"
	"sort"
	"time"

	"github.com/compforge/codegraph/internal/backend/emission"
	"github.com/compforge/codegraph/internal/backend/selection"
	"github.com/compforge/codegraph/internal/compiler/ir"
	"github.com/compforge/codegraph/internal/compiler/pipeline"
	"github.com/compforge/codegraph/internal/frontend"
)

// compilation owns one analysis attempt for Build or Compile.
// +spec=Failure or cancellation discards this attempt without changing the last Graph.
// +link=component://docs/build.md
type compilation struct {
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

func (c *compilation) begin(ctx context.Context) (*pendingAnalysis, error) {
	report := BuildReport{Snapshot: c.snapshot, Documents: sortedFiles(c.files), Diagnostics: c.diagnostics}
	plan := pipeline.Plan(c.opts.Level)
	report.Analysis.Level = c.opts.Level
	if !plan.StructureOnly {
		files, err := applyResourceRules(ctx, c.files, c.opts.ResourceReferences)
		if err != nil {
			return nil, err
		}
		c.files = files
	}
	report.Materials.Submitted = len(c.files) + len(c.failures) + len(c.diagnostics)
	report.Materials.Accepted = len(c.files)
	report.Materials.Excluded = len(c.diagnostics)
	failures := map[string]Diagnostic{}
	for name, d := range c.failures {
		if p := c.opts.Admission; p != nil {
			if tag := c.tags.ExcludedBy(Document{Path: name}, p.ExcludedTags); tag != "" {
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
	scope := ir.NewBuildScope(c.files)
	scope.Resolution = c.resolution.WithGoModule(c.opts.ModulePath)
	scope.DocumentTags = make(map[string][]Tag, len(scope.Files))
	prepared, issues := frontend.Prepare(scope, plan)
	scope = prepared.Scope
	for _, p := range report.Documents {
		f := scope.Files[p]
		scope.DocumentTags[p] = c.tags.DocumentTags(Document{Path: p, Content: f.Source, Gitlink: f.Gitlink, Symlink: f.Symlink})
		raw := len(f.Calls) + len(f.References) + len(f.TypeRelations) + len(f.ResourceReferences)
		if raw > c.opts.Analysis.RawUses-report.Analysis.RawUses {
			return nil, &BuildBudgetError{Stage: "analysis", Resource: "RawUses", Used: report.Analysis.RawUses, Adding: raw, Limit: c.opts.Analysis.RawUses}
		}
		report.Analysis.RawUses += raw
		for _, issue := range f.Issues {
			report.Diagnostics = append(report.Diagnostics, emission.ExtractionDiagnostic(f, issue))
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
		if uses > c.opts.Analysis.Uses-report.Analysis.Uses {
			return nil, &BuildBudgetError{Stage: "analysis", Resource: "Uses", Used: report.Analysis.Uses, Adding: uses, Limit: c.opts.Analysis.Uses}
		}
		report.Analysis.Uses += uses
	}
	limits := c.opts.Analysis
	config := pipeline.Config{
		EdgeCapacity: c.edgeCapacity,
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
	for _, omitted := range g.OmittedMemberReads {
		stats.OmittedMemberReads += len(omitted)
	}
	for _, i := range issues {
		report.Diagnostics = append(report.Diagnostics, emission.GapDiagnostic(c.files[i.Path], i))
	}
	input := c.opts.publicationInput(report)
	input.Failures, input.DocumentTags = failures, scope.DocumentTags
	return &pendingAnalysis{graph: g, limits: config.Limits, input: input}, nil
}

// Compile and ResumeSemanticIR return long-lived results. Build publishes
// immediately and can borrow the working index for that one operation.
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
		stats.Duration += time.Since(started)
		for _, gap := range g.Gaps {
			report.Diagnostics = append(report.Diagnostics, emission.GapDiagnostic(g.Index.Files[gap.Path], gap))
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
		Report: report, Policy: o.Admission.selectionPolicy(), SelectionSteps: o.Analysis.SelectionSteps,
		MaxNodes: o.MaxNodes, MaxRelations: o.MaxRelations, MaxEvidence: o.MaxEvidence,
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
		return newGraph(ctx, s.input.Report.Snapshot, query, map[string]Node{}, map[string]Relation{}, s.input.Report)
	}
	selected, err := selection.Select(ctx, s.view, policy, s.input.SelectionSteps)
	if err != nil {
		return nil, err
	}
	report := cloneReport(s.input.Report)
	report.Selection = selected.Report
	started := time.Now()
	out, err := emission.Emit(ctx, s.view, selected, opts, s.input.Failures)
	if err != nil {
		return nil, err
	}
	report.Diagnostics = append(report.Diagnostics, out.Diagnostics...)
	report.Publication.References = out.References
	sort.Slice(report.Diagnostics, func(i, j int) bool {
		a, b := report.Diagnostics[i], report.Diagnostics[j]
		if a.Location.Path != b.Location.Path {
			return a.Location.Path < b.Location.Path
		}
		if a.Location.StartByte != b.Location.StartByte {
			return a.Location.StartByte < b.Location.StartByte
		}
		if a.Code != b.Code {
			return a.Code < b.Code
		}
		return a.Message < b.Message
	})
	report.Nodes, report.Relations = len(out.Nodes), len(out.Relations)
	g, err := newGraph(ctx, report.Snapshot, query, out.Nodes, out.Relations, report)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	g.report.Publication.Duration = time.Since(started)
	return g, nil
}

func (b *Builder) compilation(files map[string]ir.Facts, failures map[string]Diagnostic) *compilation {
	files, excluded := b.admittedFiles(files)
	work := compilation{snapshot: b.snapshot, opts: b.opts, resolution: b.resolution, tags: b.tagMatcher, files: files, failures: failures, diagnostics: excluded}
	previous := &b.Result().report
	work.edgeCapacity = rebuildCapacity(previous.Analysis.Relations, b.opts.Analysis.Relations)
	work.nodeCapacity = rebuildCapacity(previous.Nodes, b.opts.MaxNodes)
	work.relationCapacity = rebuildCapacity(previous.Relations, b.opts.MaxRelations)
	return &work
}

func (b *Builder) assemble(ctx context.Context, files map[string]ir.Facts, failures map[string]Diagnostic) (*Graph, error) {
	work := b.compilation(files, failures)
	pending, err := work.begin(ctx)
	if err != nil {
		return nil, err
	}
	compiled, err := pending.finish(ctx)
	if err != nil {
		return nil, err
	}
	opts := b.opts.emissionOptions(b.tagMatcher, compiled.input.DocumentTags)
	opts.NodeCapacity, opts.RelationCapacity = work.nodeCapacity, work.relationCapacity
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
		MaxNodes: o.MaxNodes, MaxRelations: o.MaxRelations, MaxEvidence: o.MaxEvidence,
		Language: Language, DirectoryTags: tags.DirectoryTags,
		DocumentTags: func(name string) []Tag {
			if labels, ok := documents[name]; ok {
				return slices.Clone(labels)
			}
			return tags.DocumentTags(Document{Path: name})
		},
	}
}
