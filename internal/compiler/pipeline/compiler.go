// Package pipeline orders semantic passes for one snapshot across languages.
package pipeline

import (
	"context"
	"errors"
	"fmt"

	"github.com/compforge/codegraph/internal/extension"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg/analysis"
)

// Plan selects the work required by the analysis level. Budgets remain hard limits.
func Plan(level analysis.Level) ir.AnalysisPlan {
	switch level {
	case analysis.O0:
		return ir.AnalysisPlan{StructureOnly: true}
	case analysis.O1:
		return ir.AnalysisPlan{DemandDriven: true}
	default:
		return ir.AnalysisPlan{}
	}
}

// Config configures the compiler. Only Reaching may be shared by successive
// runs on growing prefixes of one request. It is nil for one-shot analysis.
type Config struct {
	Limits          ir.Limits
	EdgeCapacity    int
	BindingCapacity int
	Reaching        ir.ReachingCache
}

type compilation struct {
	*ir.Graph
	limits ir.Limits
	units  []extension.Unit
}

func (a Config) start(input extension.Input) *compilation {
	c := &compilation{Graph: ir.NewGraph(input.Scope, a.Limits), limits: a.Limits, units: input.Units}
	c.Plan = input.Plan
	c.Preparation.ReachingCache = a.Reaching
	c.Index.GrowEdges(a.EdgeCapacity)
	if !c.Plan.StructureOnly {
		// Reuse the engine's candidate count. A deferred selector can bind
		// in a later pass and a language may skip a candidate altogether.
		if a.BindingCapacity > 0 {
			c.Bindings = make([]ir.ReferenceBinding, 0, a.BindingCapacity)
		}
		for _, u := range c.units {
			c.Resolution.Inputs.Plans = append(c.Resolution.Inputs.Plans, ir.CallPlan{Name: u.Name, Paths: u.Paths, Operations: u.Pipeline.Calls})
		}
	}
	return c
}

// Begin prepares inputs for call resolution for O1 and O2. No adapter state is needed to finish.
func (a Config) Begin(ctx context.Context, input extension.Input) (*ir.Graph, error) {
	c := a.start(input)
	for _, unit := range c.units {
		if state := unit.Pipeline.State; state != nil {
			defer state.Release()
		}
	}
	if !c.Plan.StructureOnly {
		if err := c.Resolution.Inputs.VerifyPlans(c.Scope.Files); err != nil {
			return nil, err
		}
	}
	if err := c.run(ctx, c.preparationPhases()); err != nil {
		return nil, err
	}
	c.FinishPreparation()
	return c.Graph, nil
}

// Finish completes a fresh or restored graph before any backend can read it.
func Finish(ctx context.Context, g *ir.Graph, limits ir.Limits) error {
	c := compilation{Graph: g, limits: limits}
	if err := c.run(ctx, c.resolutionPhases()); err != nil {
		return err
	}
	g.Gaps = append(g.Gaps, g.Index.Conflicts()...)
	if debug(ctx).VerifyPhases {
		if err := g.VerifyFinal(ctx); err != nil {
			return fmt.Errorf("final result: %w", err)
		}
		return nil
	}
	return g.Verify(ctx)
}

func (c *compilation) run(ctx context.Context, phases []phase) error {
	for _, phase := range phases {
		if err := c.runPhase(ctx, phase); err != nil {
			return err
		}
		ObserveStage(ctx, phase.name)
	}
	return ctx.Err()
}

func (c *compilation) runPhase(ctx context.Context, phase phase) error {
	// Validation and dumps may still read the phase inputs.
	if phase.state != nil {
		defer phase.state.Release()
	}
	opts := debug(ctx)
	for _, p := range phase.passes {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := c.runStep(ctx, opts.Trace, phase.name, p); err != nil {
			return fmt.Errorf("%s: %s: %w", phase.name, p.name, err)
		}
	}
	if opts.VerifyPhases && phase.verify != nil {
		if err := phase.verify(ctx); err != nil {
			return fmt.Errorf("%s: verify: %w", phase.name, err)
		}
	}
	if opts.Dump != nil && (opts.DumpAfter == "" || opts.DumpAfter == phase.name) {
		if err := c.dump(ctx, opts.Dump, phase.name, opts.Path); err != nil {
			return fmt.Errorf("%s: dump: %w", phase.name, err)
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
