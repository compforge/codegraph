package pipeline

import (
	"context"
	"fmt"

	"github.com/compforge/codegraph/internal/compiler/analysis/binding"
	"github.com/compforge/codegraph/internal/compiler/analysis/dependency"
)

func (c *compilation) linkExports(ctx context.Context) error {
	if err := binding.LinkExports(ctx, c.Graph, c.limits.Evidence-c.EvidenceCount); err != nil {
		return c.contributionError(err)
	}
	return nil
}

func (c *compilation) organize(ctx context.Context) error {
	for _, u := range c.units {
		if u.Organizer != nil {
			if err := u.Organizer(ctx, c.Graph, u.Paths); err != nil {
				return fmt.Errorf("%s: %w", u.Name, err)
			}
		}
	}
	return nil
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

// +spec=Discovery transfers targets and failure reasons to uses and findings.
// Full IR, verification, dumps and trace counts still consume raw bindings.
// +link=component://docs/resource.md#语义进展与数据驻留
func (c *compilation) discoverUses(ctx context.Context) error {
	if err := dependency.DiscoverUses(ctx, c.Graph); err != nil {
		return err
	}
	opts := debug(ctx)
	if c.output == SymbolGraph && !opts.VerifyPhases && opts.Dump == nil && opts.Trace == nil {
		c.Bindings = nil
	}
	return nil
}
