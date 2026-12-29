package pipeline

import (
	"context"
	"fmt"

	"github.com/compforge/codegraph/internal/compiler/analysis/checkedcall"
	"github.com/compforge/codegraph/internal/compiler/analysis/dependency"
	"github.com/compforge/codegraph/internal/compiler/analysis/flow"
	"github.com/compforge/codegraph/internal/compiler/analysis/modulecall"
	"github.com/compforge/codegraph/internal/extension"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg/resource"
)

type step struct {
	name string
	unit string
	run  func(context.Context) error
}

type phase struct {
	name   string
	passes []step
	verify func(context.Context) error
	state  resource.Resource
}

func (p *phase) add(c *compilation, name string, paths []string, passes []extension.Pass) {
	for _, pass := range passes {
		p.passes = append(p.passes, step{name: pass.Name, unit: name, run: func(ctx context.Context) error {
			if err := pass.Run(ctx, c.Graph, paths, c.limits.Evidence-c.Index.EvidenceCount); err != nil {
				return fmt.Errorf("%s: %w", name, c.contributionError(err))
			}
			return nil
		}})
	}
}

// +spec=All units publish their inputs before a shared operation consumes them.
// +link=component://docs/compiler/pipeline.md#编译顺序
func (c *compilation) preparationPhases() []phase {
	phases := []phase{{name: "declaration analysis", verify: c.VerifyDeclarations, passes: []step{
		{name: "declarations", run: c.declare},
		{name: "organization", run: c.organize},
		{name: "structure", run: c.structure},
	}}}
	if c.Plan.StructureOnly {
		return phases
	}

	prepare := phase{name: "module preparation", verify: c.Verify}
	link := phase{name: "type hierarchy", verify: c.Verify}
	bind := phase{name: "binding and inference", verify: c.VerifyBindings}
	calls := phase{name: "call preparation"}
	for _, u := range c.units {
		prepare.add(c, u.Name, u.Paths, u.Pipeline.Prepare)
		link.add(c, u.Name, u.Paths, u.Pipeline.Link)
		bind.add(c, u.Name, u.Paths, u.Pipeline.Bind)
		calls.add(c, u.Name, u.Paths, u.Pipeline.PrepareCalls)
	}
	prepare.passes = append(prepare.passes, step{name: "link exports", run: c.linkExports})
	link.passes = append(link.passes, step{name: "hierarchy", run: c.IndexHierarchy})
	bind.passes = append(bind.passes, c.shared("classify applications", dependency.Classify))
	calls.passes = append(calls.passes, step{name: "verify call inputs", run: c.VerifyCallInputs})
	return append(phases, prepare, link, bind, calls, phase{name: "dependency preparation", verify: c.VerifyDiscovery, passes: []step{
		{name: "prepare discovery", run: c.prepareDiscovery},
	}})
}

// +spec=Only shared operations run after the checkpoint. A resumed compilation has no language units.
// +link=component://docs/compiler/pipeline.md#编译顺序
func (c *compilation) resolutionPhases() []phase {
	if c.Plan.StructureOnly {
		return nil
	}
	calls := phase{name: "call resolution", verify: c.VerifyCalls, state: &c.Resolution}
	for _, plan := range c.Resolution.Inputs.Plans {
		calls.add(c, plan.Name, plan.Paths, callPasses(plan.Operations))
	}
	return []phase{
		calls,
		{name: "dependency discovery", verify: c.Verify, passes: []step{
			c.shared("discover uses", dependency.DiscoverUses),
			c.shared("resources", dependency.BindResources),
		}},
		{name: "dependency refinement", verify: c.Verify, passes: []step{c.shared("roles", dependency.RefineUses)}},
		{name: "dependency finalization", passes: []step{c.shared("finalize dependencies", dependency.Finalize)}},
	}
}

func (c *compilation) shared(name string, run func(context.Context, *ir.Graph) error) step {
	return step{name: name, run: func(ctx context.Context) error { return run(ctx, c.Graph) }}
}

// Resuming only needs the operations declared in the checkpoint.
var callOperations = [...]extension.Pass{
	ir.ResolveChecked:         {Name: "calls", Run: checkedcall.Resolve},
	ir.ResolveModule:          {Name: "calls", Run: modulecall.Resolve},
	ir.ResolveMutableMembers:  {Name: "calls", Run: modulecall.ResolveMutableMembers},
	ir.BindArguments:          {Name: "arguments", Run: flow.BindArguments},
	ir.BindInterfaceArguments: {Name: "arguments", Run: checkedcall.Arguments},
	ir.DispatchInterfaces:     {Name: "interface dispatch", Run: flow.DispatchInterfaces},
	ir.DispatchCallbacks:      {Name: "callback dispatch", Run: checkedcall.DispatchCallbacks},
	ir.DispatchValues:         {Name: "dispatch", Run: modulecall.Dispatch},
}

func callPasses(ops []ir.CallOperation) []extension.Pass {
	passes := make([]extension.Pass, len(ops))
	for i, op := range ops {
		passes[i] = callOperations[op]
	}
	return passes
}
