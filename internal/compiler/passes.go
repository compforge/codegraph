package compiler

import (
	"context"
	"fmt"

	"github.com/compforge/codegraph/internal/compiler/pass"
	"github.com/compforge/codegraph/internal/semantic"
)

type step struct {
	name pass.ID
	run  func(context.Context) error
}

type phase struct {
	name   string
	passes []step
}

// +spec=Each pass finishes across all languages before the next consumes its facts.
// +why=Phases group related outputs. Adapters participate at individual pass boundaries.
// +link=component://docs/compiler.md#编译顺序
func (c *compilation) pipeline() []phase {
	declarations := phase{"declaration analysis", []step{
		{"declarations", c.declare},
		{"organization", c.organize},
		{"structure", c.structure},
	}}
	if c.Plan.StructureOnly {
		return []phase{declarations}
	}
	return []phase{
		declarations,
		{"flow analysis", []step{
			c.languagePass(pass.ControlFlow),
			c.languagePass(pass.ReachingDefinitions),
		}},
		{"module resolution", []step{
			c.languagePass(pass.ModuleTargets),
			c.languagePass(pass.Exports),
			{"link exports", c.linkExports},
			c.languagePass(pass.Imports),
		}},
		{"type system construction", []step{
			c.languagePass(pass.Receivers),
			c.languagePass(pass.Heritage),
			{"hierarchy", c.IndexHierarchy},
			{"type uses", c.RecordTypeUses},
			c.languagePass(pass.Contracts),
		}},
		{"binding and inference", []step{
			c.languagePass(pass.Names),
			c.languagePass(pass.Signatures),
			c.languagePass(pass.Callables),
			c.languagePass(pass.Expressions),
			c.languagePass(pass.TypeNarrowing),
		}},
		{"reference resolution", []step{
			c.languagePass(pass.Members),
			c.languagePass(pass.References),
		}},
		{"call resolution", []step{
			{"classify applications", c.Classify},
			c.languagePass(pass.Calls),
			c.languagePass(pass.Arguments),
			c.languagePass(pass.Dispatch),
		}},
		{"projection", []step{
			{"operations", c.RecordOperations},
			{"resources", c.BindResources},
			{"projection", c.Project},
		}},
	}
}

func (c *compilation) linkExports(ctx context.Context) error {
	if err := c.LinkExports(ctx, c.limits.Evidence-c.Index.EvidenceCount); err != nil {
		return c.contributionError(err)
	}
	return nil
}

func (c *compilation) declare(ctx context.Context) error {
	return c.Index.AddSources(ctx, c.Scope.Names)
}

func (c *compilation) organize(ctx context.Context) error {
	var edges []semantic.Edge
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

func (c *compilation) languagePass(id pass.ID) step {
	return step{id, func(ctx context.Context) error {
		for _, u := range c.units {
			run := u.adapter.Passes[id]
			if run == nil {
				continue
			}
			if err := run(ctx, c.Graph, u.scope.Names, c.limits.Evidence-c.Index.EvidenceCount); err != nil {
				return fmt.Errorf("%s: %w", u.name, c.contributionError(err))
			}
		}
		return nil
	}}
}
