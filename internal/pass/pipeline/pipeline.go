package pipeline

import (
	"context"
	"fmt"
	"slices"

	"github.com/compforge/codegraph/internal/analysis/dependency"
	"github.com/compforge/codegraph/internal/backend/lowering"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/internal/pass"
)

type step struct {
	name pass.ID
	run  func(context.Context) error
}

type phase struct {
	name   string
	passes []step
}

type pipelineBuilder struct {
	c      *compilation
	phases []phase
}

func (b *pipelineBuilder) add(name string, steps ...step) {
	steps = slices.DeleteFunc(steps, func(s step) bool { return s.run == nil })
	if len(steps) > 0 {
		b.phases = append(b.phases, phase{name, steps})
	}
}

func (b *pipelineBuilder) shared(id pass.ID, run func(context.Context, *ir.Graph) error) step {
	return step{id, func(ctx context.Context) error { return run(ctx, b.c.Graph) }}
}

// Resolve participation once for the snapshot. An unregistered pass and a
// phase with no remaining steps both disappear from the executable plan.
func (b *pipelineBuilder) languagePass(id pass.ID) step {
	var participants []languageUnit
	for _, u := range b.c.units {
		if u.adapter.Passes[id] != nil {
			participants = append(participants, u)
		}
	}
	if len(participants) == 0 {
		return step{}
	}
	c := b.c
	return step{id, func(ctx context.Context) error {
		for _, u := range participants {
			run := u.adapter.Passes[id]
			if err := run(ctx, c.Graph, u.scope.Names, c.limits.Evidence-c.Index.EvidenceCount); err != nil {
				return fmt.Errorf("%s: %w", u.name, c.contributionError(err))
			}
		}
		return nil
	}}
}

// +spec=Each pass finishes across all languages before the next consumes its facts.
// +why=Phases group related outputs. Adapters participate at individual pass boundaries.
// +link=component://docs/compiler.md#编译顺序
func (c *compilation) pipeline() []phase {
	b := pipelineBuilder{c: c}
	b.add("declaration analysis",
		step{"declarations", c.declare},
		step{"organization", c.organize},
		step{"structure", c.structure})
	if c.Plan.StructureOnly {
		return b.phases
	}
	b.add("flow analysis",
		b.languagePass(pass.ControlFlow),
		b.languagePass(pass.ReachingDefinitions))
	b.add("module resolution",
		b.languagePass(pass.ModuleTargets),
		b.languagePass(pass.Exports),
		step{"link exports", c.linkExports},
		b.languagePass(pass.Imports))
	b.add("type hierarchy",
		b.languagePass(pass.Receivers),
		b.languagePass(pass.Heritage),
		step{"hierarchy", c.IndexHierarchy},
		b.languagePass(pass.Contracts))
	b.add("binding and inference",
		b.languagePass(pass.Names),
		b.languagePass(pass.Signatures),
		b.languagePass(pass.Callables),
		b.languagePass(pass.MemberFlow),
		b.languagePass(pass.GuardOperands),
		b.languagePass(pass.FlowConditions),
		b.languagePass(pass.TypeNarrowing),
		b.languagePass(pass.Inference))
	b.add("reference resolution",
		b.languagePass(pass.Members),
		b.languagePass(pass.References))
	b.add("call resolution",
		b.shared("classify applications", dependency.Classify),
		b.languagePass(pass.Calls),
		b.languagePass(pass.Arguments),
		b.languagePass(pass.Dispatch))
	b.add("dependency discovery",
		b.languagePass(pass.MemberEvidence),
		b.shared("discover uses", dependency.DiscoverUses),
		b.shared("resources", dependency.BindResources))
	b.add("dependency refinement",
		b.languagePass(pass.TypeRoles),
		b.shared("roles", dependency.RefineUses))
	b.add("graph lowering",
		b.shared("type uses", dependency.RecordTypeUses),
		b.shared("lower dependencies", lowering.Dependencies))
	return b.phases
}
