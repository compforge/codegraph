package pipeline

import (
	"context"
	"errors"
	"fmt"
	"sort"

	"github.com/compforge/codegraph/internal/analysis"
	"github.com/compforge/codegraph/internal/language"
)

type Lookup func(string) analysis.Adapter

// Analyzer configures the compiler. All mutable state belongs to a single run.
type Analyzer struct {
	Limits analysis.Limits
	Lookup Lookup
}

type languageUnit struct {
	name    string
	scope   analysis.BuildScope
	adapter analysis.Adapter
	binding analysis.BindResult
}

type compilation struct {
	*analysis.SemanticGraph
	limits analysis.Limits
	units  []languageUnit
}

type pass struct {
	name string
	run  func(context.Context) error
}

// +spec=Every language finishes a pass before any consumes its output.
// +link=component://docs/build.md
func (c *compilation) passes() []pass {
	return []pass{
		{"declarations", c.declare},
		{"organization", c.organize},
		{"structure", c.structure},
		{"bindings", c.bind},
		{"type uses", c.RecordTypeUses},
		{"contracts", c.contracts},
		c.languagePass(analysis.References),
		{"classify applications", c.Classify},
		c.languagePass(analysis.Calls),
		c.languagePass(analysis.Arguments),
		c.languagePass(analysis.Dispatch),
		{"operations", c.RecordOperations},
		{"resources", c.BindResources},
		{"projection", c.Project},
	}
}

func (a Analyzer) compile(scope analysis.BuildScope) *compilation {
	c := &compilation{SemanticGraph: analysis.NewSemanticGraph(scope, a.Limits), limits: a.Limits}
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

func (a Analyzer) Analyze(ctx context.Context, scope analysis.BuildScope) (*analysis.SemanticGraph, []analysis.Gap, error) {
	c := a.compile(scope)
	for _, p := range c.passes() {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		if err := p.run(ctx); err != nil {
			return nil, nil, fmt.Errorf("%s: %w", p.name, err)
		}
		if err := c.check(ctx); err != nil {
			return nil, nil, fmt.Errorf("%s: %w", p.name, err)
		}
	}
	c.Gaps = append(c.Gaps, c.Index.Conflicts()...)
	return c.SemanticGraph, c.Gaps, nil
}

func (c *compilation) check(ctx context.Context) error {
	if err := c.Index.Err(); err != nil {
		return err
	}
	if len(c.Index.Entities) > c.limits.Entities {
		return ErrNodeLimit
	}
	if c.Index.EvidenceCount > c.limits.Evidence {
		return analysis.ErrEvidenceLimit
	}
	if len(c.Index.Edges) > c.limits.Relations {
		return analysis.ErrEdgeLimit
	}
	return ctx.Err()
}

func (c *compilation) declare(ctx context.Context) error {
	return c.Index.AddSources(ctx, c.Scope.Names)
}

func (c *compilation) organize(ctx context.Context) error {
	var edges []analysis.Edge
	for _, u := range c.units {
		if u.adapter.Organizer == nil {
			continue
		}
		org, err := u.adapter.Organizer.Organize(ctx, u.scope)
		if err != nil {
			return fmt.Errorf("%s: %w", u.name, err)
		}
		c.Index.RegisterEntities(org)
		edges = append(edges, org.Edges...)
	}
	// All member endpoints must exist before indexing contains by name.
	for _, e := range edges {
		c.Index.Add(e)
	}
	return nil
}

func (c *compilation) structure(ctx context.Context) error {
	if err := c.Index.AttachNamespaces(ctx, c.Scope.Names); err != nil {
		return err
	}
	return c.Index.AttachDeclarations(ctx, c.Scope.Names)
}

func (c *compilation) bind(ctx context.Context) error {
	for i := range c.units {
		u := &c.units[i]
		if u.adapter.Binder == nil {
			continue
		}
		b, err := u.adapter.Binder.Bind(ctx, u.scope, c.Index, c.limits.Evidence-c.Index.EvidenceCount)
		if err != nil {
			return fmt.Errorf("%s: %w", u.name, c.contributionError(err))
		}
		for _, e := range b.Edges {
			c.Index.Add(e)
		}
		c.Gaps = append(c.Gaps, b.Issues...)
		u.binding = b
		if err := c.check(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (c *compilation) contracts(ctx context.Context) error {
	for _, u := range c.units {
		if u.binding.Contracts == nil {
			continue
		}
		edges, err := u.binding.Contracts(ctx, c.SemanticGraph, c.limits.Evidence-c.Index.EvidenceCount)
		if err != nil {
			return fmt.Errorf("%s: %w", u.name, c.contributionError(err))
		}
		for _, e := range edges {
			c.Index.Add(e)
		}
		if err := c.check(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (c *compilation) languagePass(phase analysis.Phase) pass {
	return pass{string(phase), func(ctx context.Context) error {
		for _, u := range c.units {
			run := u.binding.Passes[phase]
			if run == nil {
				continue
			}
			if err := run(ctx, c.SemanticGraph, c.limits.Evidence-c.Index.EvidenceCount); err != nil {
				return fmt.Errorf("%s: %w", u.name, c.contributionError(err))
			}
		}
		return nil
	}}
}

func Build(ctx context.Context, scope analysis.BuildScope, nodes, edges, evidence int, lookup Lookup) (*analysis.SemanticGraph, []analysis.Gap, error) {
	a := Analyzer{Limits: analysis.Limits{Entities: nodes, Relations: edges, Evidence: evidence}, Lookup: lookup}
	scope, issues := language.Prepare(scope)
	index, gaps, err := a.Analyze(ctx, scope)
	return index, append(issues, gaps...), err
}

var ErrNodeLimit = analysis.ErrEntityLimit

func Builtins(ctx context.Context, files map[string]analysis.Facts, module string, nodes, edges, evidence int) (*analysis.SemanticGraph, []analysis.Gap, error) {
	return Build(ctx, analysis.NewBuildScope(files, module), nodes, edges, evidence, language.Lookup)
}

func BuiltinsWithResolution(ctx context.Context, files map[string]analysis.Facts, module string, resolution analysis.ResolutionContext, nodes, edges, evidence int) (*analysis.SemanticGraph, []analysis.Gap, error) {
	scope := analysis.NewBuildScope(files, module)
	scope.Resolution = resolution
	return Build(ctx, scope, nodes, edges, evidence, language.Lookup)
}

// Language adapters receive the remaining evidence allowance for bounded
// candidate expansion. Their sentinel denotes exceeding that allowance.
func (c *compilation) contributionError(err error) error {
	index := c.Index
	if errors.Is(err, analysis.ErrEdgeLimit) || errors.Is(err, analysis.ErrEvidenceLimit) {
		return &analysis.LimitError{Resource: "Evidence", Used: index.EvidenceCount, Adding: c.limits.Evidence - index.EvidenceCount + 1, Limit: c.limits.Evidence}
	}
	return err
}
