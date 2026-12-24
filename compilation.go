package codegraph

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/compforge/codegraph/internal/backend/emission"
	"github.com/compforge/codegraph/internal/backend/selection"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/internal/language"
	"github.com/compforge/codegraph/internal/pass/pipeline"
)

// compilation owns one build attempt; only Builder may publish its completed result.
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

func (c *compilation) Run(ctx context.Context) (*Graph, error) {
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
	scope := ir.NewBuildScope(c.files, c.opts.ModulePath)
	scope.Resolution = c.resolution
	scope.DocumentTags = make(map[string][]Tag, len(scope.Files))
	scope, issues := language.Prepare(scope, plan)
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
		for range f.CandidateCalls {
			uses++
		}
		for range f.CandidateTypes {
			uses++
		}
		for range plan.CandidateReferences(f) {
			uses++
		}
		if uses > c.opts.Analysis.Uses-report.Analysis.Uses {
			return nil, &BuildBudgetError{Stage: "analysis", Resource: "Uses", Used: report.Analysis.Uses, Adding: uses, Limit: c.opts.Analysis.Uses}
		}
		report.Analysis.Uses += uses
	}
	limits := c.opts.Analysis
	config := pipeline.Config{
		Lookup:       language.Lookup,
		EdgeCapacity: c.edgeCapacity,
		Plan:         plan,
		Limits: ir.Limits{
			Entities: limits.Entities, Relations: limits.Relations, Evidence: limits.Evidence,
			TypeSteps: limits.TypeSteps, FlowSteps: limits.FlowSteps,
		},
	}
	started := time.Now()
	model, err := config.Compile(ctx, scope)

	report.Analysis.Duration = time.Since(started)
	if err != nil {
		var limit *ir.LimitError
		if errors.As(err, &limit) {
			err = &BuildBudgetError{Stage: "analysis", Resource: limit.Resource, Used: limit.Used, Adding: limit.Adding, Limit: limit.Limit}
		}
		if errors.Is(err, ir.ErrEvidenceLimit) {
			err = &BuildBudgetError{Stage: "analysis", Resource: "Evidence", Used: c.opts.Analysis.Evidence, Adding: 1, Limit: c.opts.Analysis.Evidence}
		}
		return nil, err
	}
	issues = append(issues, model.Gaps...)
	index := model.Index
	for _, edge := range index.Edges {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		_, source := index.Entities[edge.Source]
		_, target := index.Entities[edge.Target]
		if !source || !target {
			return nil, fmt.Errorf("analysis relation has unregistered endpoint: kind=%s path=%s start=%d", edge.Kind, edge.Path, edge.Span.Start)
		}
	}
	report.Analysis.Resolutions = model.ResolutionCounts()
	for _, omitted := range model.OmittedMemberReads {
		report.Analysis.OmittedMemberReads += len(omitted)
	}
	report.Analysis.Entities = len(index.Entities)
	report.Analysis.Relations = len(index.Edges)
	report.Analysis.Evidence = index.EvidenceCount
	report.Analysis.TypeSteps = model.Values.Steps
	report.Analysis.FlowSteps = model.FlowSteps
	for _, i := range issues {
		report.Diagnostics = append(report.Diagnostics, emission.GapDiagnostic(c.files[i.Path], i))
	}
	selected, err := selection.Select(ctx, index, c.opts.Admission.selectionPolicy(), c.opts.Analysis.SelectionSteps)
	if err != nil {
		return nil, err
	}
	report.Selection = selected.Report
	started = time.Now()
	opts := c.opts.emissionOptions(c.tags, scope.DocumentTags)
	opts.NodeCapacity, opts.RelationCapacity = c.nodeCapacity, c.relationCapacity
	out, err := emission.Emit(ctx, index, selected, opts, failures)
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
	g, err := newGraph(ctx, c.snapshot, c.opts, out.Nodes, out.Relations, report)
	if err != nil {
		return nil, err
	}
	g.report.Publication.Duration = time.Since(started)
	return g, nil
}

func (b *Builder) assemble(ctx context.Context, files map[string]ir.Facts, failures map[string]Diagnostic) (*Graph, error) {
	files, excluded := b.admittedFiles(files)
	work := compilation{snapshot: b.snapshot, opts: b.opts, resolution: b.resolution, tags: b.tagMatcher, files: files, failures: failures, diagnostics: excluded}
	previous := &b.Result().report
	work.edgeCapacity = rebuildCapacity(previous.Analysis.Relations, b.opts.Analysis.Relations)
	work.nodeCapacity = rebuildCapacity(previous.Nodes, b.opts.MaxNodes)
	work.relationCapacity = rebuildCapacity(previous.Relations, b.opts.MaxRelations)
	return work.Run(ctx)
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
		DocumentTags: func(name string, f ir.Facts) []Tag {
			if labels, ok := documents[name]; ok {
				return labels
			}
			return tags.DocumentTags(Document{Path: name, Content: f.Source, Gitlink: f.Gitlink, Symlink: f.Symlink})
		},
	}
}
