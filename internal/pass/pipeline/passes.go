package pipeline

import (
	"context"
	"fmt"

	"github.com/compforge/codegraph/internal/analysis/binding"
	"github.com/compforge/codegraph/internal/ir"
)

func (c *compilation) linkExports(ctx context.Context) error {
	if err := binding.LinkExports(ctx, c.Graph, c.limits.Evidence-c.Index.EvidenceCount); err != nil {
		return c.contributionError(err)
	}
	return nil
}

func (c *compilation) declare(ctx context.Context) error {
	return c.Index.AddSources(ctx, c.Scope.Names)
}

func (c *compilation) organize(ctx context.Context) error {
	var edges []ir.Edge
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
