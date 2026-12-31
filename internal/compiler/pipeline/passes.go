package pipeline

import (
	"context"
	"fmt"

	"github.com/compforge/codegraph/internal/compiler/analysis/binding"
	"github.com/compforge/codegraph/internal/compiler/analysis/dependency"
	"github.com/compforge/codegraph/internal/ir"
)

func (c *compilation) linkExports(ctx context.Context) error {
	if err := binding.LinkExports(ctx, c.Graph, c.limits.Evidence-c.Index.EvidenceCount); err != nil {
		return c.contributionError(err)
	}
	return nil
}

func (c *compilation) moduleItems(ctx context.Context) error {
	return c.Index.DeclareModuleItems(ctx, c.Scope.Names)
}

func (c *compilation) organize(ctx context.Context) error {
	var edges []ir.Edge
	for _, u := range c.units {
		if u.Organizer == nil {
			continue
		}
		local := c.Scope
		local.Names = u.Paths
		org, err := u.Organizer.Organize(ctx, local)
		if err != nil {
			return fmt.Errorf("%s: %w", u.Name, err)
		}
		c.Index.RegisterNodes(org)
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

// +spec=Every document participates, even if its language has no call passes.
// +link=component://docs/compiler/pipeline.md#依赖发现的输入
func (c *compilation) prepareDiscovery(ctx context.Context) error {
	for _, unit := range c.units {
		for _, path := range unit.Paths {
			if err := ctx.Err(); err != nil {
				return err
			}
			c.DiscoveryFor(path).Rules = unit.Pipeline.DiscoveryRules
		}
	}
	return dependency.PrepareDiscovery(ctx, c.Graph)
}
