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
		if !c.Plan.StructureOnly {
			c.CallPlans = append(c.CallPlans, ir.CallPlan{Name: name, Paths: local.Names, Strategy: unit.passes.Calls})
		}
		c.units = append(c.units, unit)
	}
	return c
}

// Begin prepares inputs for call resolution for O1 and O2. No adapter state is needed to finish.
func (a Config) Begin(ctx context.Context, scope ir.BuildScope) (*ir.Graph, error) {
	c := a.start(scope)
	if err := c.run(ctx, c.preparationPhases()); err != nil {
		return nil, err
	}
	// +spec=Call resolution and publication consume only prepared facts.
	// Release the language environments on both views of the build.
	// +link=component://docs/ir.md#事实的生命周期
	c.Scope.Resolution = ir.ResolutionContext{}
	c.Index.Resolution = ir.ResolutionContext{}
	return c.Graph, nil
}

// Finish completes a fresh or restored graph before any backend can read it.
func Finish(ctx context.Context, g *ir.Graph, limits ir.Limits) error {
	c := compilation{Graph: g, limits: limits}
	if err := c.run(ctx, c.resolutionPhases()); err != nil {
		return err
	}
	g.Gaps = append(g.Gaps, g.Index.Conflicts()...)
	return g.Verify(ctx)
}

func (c *compilation) run(ctx context.Context, phases []phase) error {
	for _, phase := range phases {
		for _, p := range phase.passes {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := p.run(ctx); err != nil {
				return fmt.Errorf("%s: %s: %w", phase.name, p.name, err)
			}
			if err := c.check(ctx); err != nil {
				return fmt.Errorf("%s: %s: %w", phase.name, p.name, err)
			}
		}
	}
	return ctx.Err()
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
