// Package compiler orders semantic passes for one snapshot across languages.
package compiler

import (
	"context"
	"errors"
	"fmt"
	"sort"

	"github.com/compforge/codegraph/internal/language/adapters"
	"github.com/compforge/codegraph/internal/semantic"
	"github.com/compforge/codegraph/pkg"
)

type Lookup func(string) adapters.Adapter

// Plan selects the work required by the analysis level. Budgets remain hard limits.
func Plan(level pkg.AnalysisLevel) semantic.AnalysisPlan {
	switch level {
	case pkg.O0:
		return semantic.AnalysisPlan{StructureOnly: true}
	case pkg.O1:
		return semantic.AnalysisPlan{DemandDriven: true}
	default:
		return semantic.AnalysisPlan{}
	}
}

// Config configures the compiler. All mutable state belongs to a single run.
type Config struct {
	Plan   semantic.AnalysisPlan
	Limits semantic.Limits
	Lookup Lookup
}

type languageUnit struct {
	name    string
	scope   semantic.BuildScope
	adapter adapters.Adapter
}

type compilation struct {
	*semantic.Graph
	limits semantic.Limits
	units  []languageUnit
}

func (a Config) start(scope semantic.BuildScope) *compilation {
	c := &compilation{Graph: semantic.NewGraph(scope, a.Limits), limits: a.Limits}
	c.Plan = a.Plan
	groups := map[string][]string{}
	for _, p := range scope.Names {
		lang := scope.Files[p].Language
		groups[lang] = append(groups[lang], p)
	}
	names := make([]string, 0, len(groups))
	for name := range groups {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		local := scope
		local.Names = groups[name]
		c.units = append(c.units, languageUnit{name: name, scope: local, adapter: a.Lookup(name)})
	}
	return c
}

func (a Config) Compile(ctx context.Context, scope semantic.BuildScope) (*semantic.Graph, error) {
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
		return semantic.ErrEntityLimit
	}
	if c.Index.EvidenceCount > c.limits.Evidence {
		return semantic.ErrEvidenceLimit
	}
	if len(c.Index.Edges) > c.limits.Relations {
		return semantic.ErrEdgeLimit
	}
	return ctx.Err()
}

// Language adapters receive the remaining evidence allowance for bounded
// candidate expansion. Their sentinel denotes exceeding that allowance.
func (c *compilation) contributionError(err error) error {
	index := c.Index
	var budget *semantic.LimitError
	if errors.As(err, &budget) {
		return err
	}
	if errors.Is(err, semantic.ErrEdgeLimit) || errors.Is(err, semantic.ErrEvidenceLimit) {
		return &semantic.LimitError{Resource: "Evidence", Used: index.EvidenceCount, Adding: c.limits.Evidence - index.EvidenceCount + 1, Limit: c.limits.Evidence}
	}
	return err
}
