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

// Config selects limits, initial capacities and optional state for growing
// prefixes of one request.
type Config struct {
	Limits          ir.Limits
	EdgeCapacity    int
	BindingCapacity int
	Incremental     ir.IncrementalState
}

// Output determines which facts still have a reader after dependency discovery.
type Output uint8

const (
	SemanticIR  Output = iota // Exposes the original binding table through View.
	SymbolGraph               // Publishes resolved uses and their evidence.
)

type compilation struct {
	*ir.Graph
	limits ir.Limits
	units  []extension.Unit
	output Output
}

func (a Config) start(input extension.Input) *compilation {
	input.Graph.BeginAnalysis(a.Limits)
	c := &compilation{Graph: input.Graph, limits: a.Limits, units: input.Units}
	c.Preparation.Incremental = a.Incremental
	c.GrowEdges(a.EdgeCapacity - len(c.Edges))
	if !c.Plan.StructureOnly {
		c.Preparation.BindingCapacity = a.BindingCapacity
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
func Finish(ctx context.Context, g *ir.Graph, limits ir.Limits, output Output) error {
	c := compilation{Graph: g, limits: limits, output: output}
	if err := c.run(ctx, c.resolutionPhases()); err != nil {
		return err
	}
	g.RecordFindings(g.Conflicts()...)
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
	if phase.finish != nil {
		defer phase.finish()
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
	if err := c.Err(); err != nil {
		return err
	}
	if len(c.Nodes) > c.limits.Entities {
		return ir.ErrEntityLimit
	}
	if c.EvidenceCount > c.limits.Evidence {
		return ir.ErrEvidenceLimit
	}
	if len(c.Edges) > c.limits.Relations {
		return ir.ErrEdgeLimit
	}
	return ctx.Err()
}

// Language adapters receive the remaining evidence allowance for bounded
// candidate expansion. Their sentinel denotes exceeding that allowance.
func (c *compilation) contributionError(err error) error {
	var budget *ir.LimitError
	if errors.As(err, &budget) {
		return err
	}
	if errors.Is(err, ir.ErrEdgeLimit) || errors.Is(err, ir.ErrEvidenceLimit) {
		return &ir.LimitError{Resource: "Evidence", Used: c.EvidenceCount, Adding: c.limits.Evidence - c.EvidenceCount + 1, Limit: c.limits.Evidence}
	}
	return err
}
