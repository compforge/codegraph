package pipeline

import (
	"context"
	"fmt"

	"github.com/compforge/codegraph/internal/analysis/dependency"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/internal/pass"
)

type step struct {
	name string
	run  func(context.Context) error
}

type phase struct {
	name   string
	passes []step
}

func (p *phase) add(c *compilation, unit languageUnit, steps []pass.Step) {
	for _, s := range steps {
		p.passes = append(p.passes, step{s.Name, func(ctx context.Context) error {
			if err := s.Run(ctx, c.Graph, unit.scope.Names, c.limits.Evidence-c.Index.EvidenceCount); err != nil {
				return fmt.Errorf("%s: %w", unit.name, c.contributionError(err))
			}
			return nil
		}})
	}
}

// +spec=All units publish their inputs before a shared operation consumes them.
// +link=component://docs/pass.md#编译顺序
func (c *compilation) prefix() []phase {
	phases := []phase{{"declaration analysis", []step{
		{"declarations", c.declare},
		{"organization", c.organize},
		{"structure", c.structure},
	}}}
	if c.Plan.StructureOnly {
		return phases
	}

	prepare := phase{name: "module preparation"}
	link := phase{name: "type hierarchy"}
	bind := phase{name: "binding and inference"}
	calls := phase{name: "call resolution"}
	refine := phase{name: "language refinement"}
	for _, u := range c.units {
		prepare.add(c, u, u.passes.Prepare)
		link.add(c, u, u.passes.Link)
		bind.add(c, u, u.passes.Bind)
		calls.add(c, u, u.passes.Calls)
		refine.add(c, u, u.passes.Refine)
	}
	prepare.passes = append(prepare.passes, step{"link exports", c.linkExports})
	link.passes = append(link.passes, step{"hierarchy", c.IndexHierarchy})
	bind.passes = append(bind.passes, c.shared("classify applications", dependency.Classify))
	phases = append(phases, prepare, link, bind)
	if len(calls.passes) > 0 {
		phases = append(phases, calls)
	}
	return append(phases, phase{"dependency discovery", []step{
		c.shared("discover uses", dependency.DiscoverUses),
		c.shared("resources", dependency.BindResources),
	}}, refine)
}

// +spec=Only shared operations run after the checkpoint. A resumed compilation has no language units.
// +link=component://docs/pass.md#编译顺序
func (c *compilation) suffix() []phase {
	if c.Plan.StructureOnly {
		return nil
	}
	return []phase{
		{"dependency refinement", []step{c.shared("roles", dependency.RefineUses)}},
		{"dependency finalization", []step{c.shared("finalize dependencies", dependency.Finalize)}},
	}
}

func (c *compilation) shared(name string, run func(context.Context, *ir.Graph) error) step {
	return step{name, func(ctx context.Context) error { return run(ctx, c.Graph) }}
}
