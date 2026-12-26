package pipeline

import (
	"context"
	"fmt"

	"github.com/compforge/codegraph/internal/analysis/checkedcall"
	"github.com/compforge/codegraph/internal/analysis/dependency"
	"github.com/compforge/codegraph/internal/analysis/flow"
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
		prepare.add(c, u.Name, u.Paths, u.Passes.Prepare)
		link.add(c, u.Name, u.Paths, u.Passes.Link)
		bind.add(c, u.Name, u.Paths, u.Passes.Bind)
		calls.add(c, u.Name, u.Paths, u.Passes.PrepareCalls)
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
	for _, plan := range c.CallInputs.Plans {
		calls.add(c, plan.Name, plan.Paths, callSteps(plan.Operations))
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

// Resuming only needs the operations declared in the checkpoint.
var callOperations = [...]pass.Step{
	ir.ResolveChecked:         {Name: "calls", Run: checkedcall.Resolve},
	ir.ResolveModule:          {Name: "calls", Run: modulecall.Resolve},
	ir.ResolveMutableMembers:  {Name: "calls", Run: modulecall.ResolveMutableMembers},
	ir.BindArguments:          {Name: "arguments", Run: flow.BindArguments},
	ir.BindInterfaceArguments: {Name: "arguments", Run: checkedcall.Arguments},
	ir.DispatchInterfaces:     {Name: "interface dispatch", Run: flow.DispatchInterfaces},
	ir.DispatchCallbacks:      {Name: "callback dispatch", Run: checkedcall.DispatchCallbacks},
	ir.DispatchValues:         {Name: "dispatch", Run: modulecall.Dispatch},
}

func callSteps(ops []ir.CallOperation) []pass.Step {
	steps := make([]pass.Step, len(ops))
	for i, op := range ops {
		steps[i] = callOperations[op]
	}
	return steps
}
