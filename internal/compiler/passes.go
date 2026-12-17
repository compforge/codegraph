package compiler

import (
	"context"
	"fmt"

	"github.com/compforge/codegraph/internal/compiler/pass"
	"github.com/compforge/codegraph/internal/semantic"
)

type step struct {
	name string
	run  func(context.Context) error
}

// +spec=Every language finishes a pass before any consumes its output.
// +link=component://docs/compiler.md
func (c *compilation) passes() []step {
	return []step{
		{"declarations", c.declare},
		{"organization", c.organize},
		{"structure", c.structure},
		c.languagePass(pass.ModuleTargets),
		c.languagePass(pass.ControlFlow),
		c.languagePass(pass.ReachingDefinitions),
		c.languagePass(pass.Exports),
		{"link exports", c.linkExports},
		c.languagePass(pass.Imports),
		c.languagePass(pass.Receivers),
		c.languagePass(pass.Heritage),
		{"hierarchy", c.IndexHierarchy},
		{"type uses", c.RecordTypeUses},
		c.languagePass(pass.Contracts),
		c.languagePass(pass.Names),
		c.languagePass(pass.Signatures),
		c.languagePass(pass.Callables),
		c.languagePass(pass.Expressions),
		c.languagePass(pass.TypeNarrowing),
		c.languagePass(pass.Members),
		c.languagePass(pass.References),
		{"classify applications", c.Classify},
		c.languagePass(pass.Calls),
		c.languagePass(pass.Arguments),
		c.languagePass(pass.Dispatch),
		{"operations", c.RecordOperations},
		{"resources", c.BindResources},
		{"projection", c.Project},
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

func (c *compilation) languagePass(phase pass.Phase) step {
	return step{string(phase), func(ctx context.Context) error {
		for _, u := range c.units {
			run := u.adapter.Passes[phase]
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
