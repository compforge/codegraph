// Package pipeline orders semantic passes for one snapshot across languages.
package pipeline

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/internal/language/adapters"
	"github.com/compforge/codegraph/internal/pass"
	"github.com/compforge/codegraph/pkg"
)

type Lookup func(string) adapters.Adapter

// Plan selects the work required by the analysis level. Budgets remain hard limits.
func Plan(level pkg.AnalysisLevel) ir.AnalysisPlan {
	switch level {
	case pkg.O0:
		return ir.AnalysisPlan{StructureOnly: true}
	case pkg.O1:
		return ir.AnalysisPlan{DemandDriven: true}
	default:
		return ir.AnalysisPlan{}
	}
}

// Config configures the compiler. All mutable state belongs to a single run.
type Config struct {
	Plan         ir.AnalysisPlan
	Limits       ir.Limits
	Lookup       Lookup
	EdgeCapacity int
}

type languageUnit struct {
	name      string
	scope     ir.BuildScope
	organizer adapters.Organizer
	passes    pass.Plan
}

type compilation struct {
	*ir.Graph
	limits ir.Limits
	units  []languageUnit
}

func (a Config) start(scope ir.BuildScope) *compilation {
	c := &compilation{Graph: ir.NewGraph(scope, a.Limits), limits: a.Limits}
	c.Plan = a.Plan
	c.Index.PreallocateEdges(a.EdgeCapacity)
	groups := map[string][]string{}
	compilers := map[string]string{}
	for _, path := range scope.Names {
		lang := scope.Files[path].Language
		name, ok := compilers[lang]
		if !ok {
			name = a.Lookup(lang).CompileAs
			if name == "" {
				name = lang
			}
			compilers[lang] = name
		}
		groups[name] = append(groups[name], path)
	}
	for _, name := range slices.Sorted(maps.Keys(groups)) {
		adapter := a.Lookup(name)
		local := scope
		local.Names = groups[name]
		unit := languageUnit{name: name, scope: local, organizer: adapter.Organizer}
		if !c.Plan.StructureOnly && adapter.Passes != nil {
			unit.passes = adapter.Passes()
		}
		c.units = append(c.units, unit)
	}
	return c
}

// Result separates the completed semantic facts from per-run diagnostics and costs.
type Result struct {
	IR       ir.View
	Analysis pkg.AnalysisReport
}

// Compile finishes analysis and checks every endpoint before handing the
// result to any consumer. Only passes have access to the working graph.
func (a Config) Compile(ctx context.Context, scope ir.BuildScope) (*Result, error) {
	g, err := a.compile(ctx, scope)
	if err != nil {
		return nil, err
	}
	x := g.Index
	for _, edge := range x.Edges {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		_, source := x.Entities[edge.Source]
		_, target := x.Entities[edge.Target]
		if !source || !target {
			return nil, fmt.Errorf("analysis relation has unregistered endpoint: kind=%s path=%s start=%d", edge.Kind, edge.Path, edge.Span.Start)
		}
	}
	stats := pkg.AnalysisReport{
		Entities: len(x.Entities), Relations: len(x.Edges), Evidence: x.EvidenceCount,
		TypeSteps: g.Values.Steps, FlowSteps: g.FlowSteps, Resolutions: g.ResolutionCounts(),
	}
	for _, omitted := range g.OmittedMemberReads {
		stats.OmittedMemberReads += len(omitted)
	}
	return &Result{IR: g.View(), Analysis: stats}, nil
}

func (a Config) compile(ctx context.Context, scope ir.BuildScope) (*ir.Graph, error) {
	c := a.start(scope)
	for _, phase := range c.pipeline() {
		for _, p := range phase.passes {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if err := p.run(ctx); err != nil {
				return nil, fmt.Errorf("%s: %s: %w", phase.name, p.name, err)
			}
			if err := c.check(ctx); err != nil {
				return nil, fmt.Errorf("%s: %s: %w", phase.name, p.name, err)
			}
		}
	}
	c.Gaps = append(c.Gaps, c.Index.Conflicts()...)
	return c.Graph, nil
}

func (c *compilation) check(ctx context.Context) error {
	if err := c.Index.Err(); err != nil {
		return err
	}
	if len(c.Index.Entities) > c.limits.Entities {
		return ir.ErrEntityLimit
	}
	if c.Index.EvidenceCount > c.limits.Evidence {
		return ir.ErrEvidenceLimit
	}
	if len(c.Index.Edges) > c.limits.Relations {
		return ir.ErrEdgeLimit
	}
	return ctx.Err()
}

// Language adapters receive the remaining evidence allowance for bounded
// candidate expansion. Their sentinel denotes exceeding that allowance.
func (c *compilation) contributionError(err error) error {
	index := c.Index
	var budget *ir.LimitError
	if errors.As(err, &budget) {
		return err
	}
	if errors.Is(err, ir.ErrEdgeLimit) || errors.Is(err, ir.ErrEvidenceLimit) {
		return &ir.LimitError{Resource: "Evidence", Used: index.EvidenceCount, Adding: c.limits.Evidence - index.EvidenceCount + 1, Limit: c.limits.Evidence}
	}
	return err
}
