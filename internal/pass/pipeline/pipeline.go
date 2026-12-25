package pipeline

import (
	"context"
	"fmt"

	"github.com/compforge/codegraph/internal/analysis/dependency"
	"github.com/compforge/codegraph/internal/analysis/flow"
	"github.com/compforge/codegraph/internal/analysis/gocall"
	"github.com/compforge/codegraph/internal/analysis/modulecall"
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

func (p *phase) add(c *compilation, name string, paths []string, steps []pass.Step) {
	for _, s := range steps {
		p.passes = append(p.passes, step{s.Name, func(ctx context.Context) error {
			if err := s.Run(ctx, c.Graph, paths, c.limits.Evidence-c.Index.EvidenceCount); err != nil {
				return fmt.Errorf("%s: %w", name, c.contributionError(err))
			}
			return nil
		}})
	}
}

// +spec=All units publish their inputs before a shared operation consumes them.
// +link=component://docs/pass.md#编译顺序
func (c *compilation) preparationPhases() []phase {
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
	calls := phase{name: "call preparation"}
	for _, u := range c.units {
		prepare.add(c, u.name, u.scope.Names, u.passes.Prepare)
		link.add(c, u.name, u.scope.Names, u.passes.Link)
		bind.add(c, u.name, u.scope.Names, u.passes.Bind)
		calls.add(c, u.name, u.scope.Names, u.passes.PrepareCalls)
	}
	prepare.passes = append(prepare.passes, step{"link exports", c.linkExports})
	link.passes = append(link.passes, step{"hierarchy", c.IndexHierarchy})
	bind.passes = append(bind.passes, c.shared("classify applications", dependency.Classify))
	return append(phases, prepare, link, bind, calls, phase{"dependency preparation", []step{
		{"prepare discovery", c.prepareDiscovery},
	}})
}

// +spec=Only shared operations run after the checkpoint. A resumed compilation has no language units.
// +link=component://docs/pass.md#编译顺序
func (c *compilation) resolutionPhases() []phase {
	if c.Plan.StructureOnly {
		return nil
	}
	calls := phase{name: "call resolution"}
	for _, plan := range c.CallPlans {
		calls.add(c, plan.Name, plan.Paths, callSteps(plan.Strategy))
	}
	return []phase{
		calls,
		{"dependency discovery", []step{
			c.shared("discover uses", dependency.DiscoverUses),
			c.shared("resources", dependency.BindResources),
		}},
		{"dependency refinement", []step{c.shared("roles", dependency.RefineUses)}},
		{"dependency finalization", []step{c.shared("finalize dependencies", dependency.Finalize)}},
	}
}

func (c *compilation) shared(name string, run func(context.Context, *ir.Graph) error) step {
	return step{name, func(ctx context.Context) error { return run(ctx, c.Graph) }}
}

// +spec=The plan selects a fixed program over IR. Resuming never constructs an adapter.
func callSteps(strategy ir.CallStrategy) []pass.Step {
	switch strategy {
	case ir.GoCalls:
		return []pass.Step{
			{Name: "calls", Run: gocall.Resolve},
			{Name: "arguments", Run: gocall.Arguments},
			{Name: "interface dispatch", Run: flow.DispatchInterfaces},
			{Name: "callback dispatch", Run: gocall.DispatchCallbacks},
		}
	case ir.ModuleCalls:
		return []pass.Step{{Name: "calls", Run: modulecall.Resolve}}
	case ir.ECMACalls:
		return []pass.Step{
			{Name: "calls", Run: modulecall.ResolveECMA},
			{Name: "arguments", Run: flow.BindArguments},
			{Name: "dispatch", Run: modulecall.Dispatch},
		}
	}
	return nil
}
