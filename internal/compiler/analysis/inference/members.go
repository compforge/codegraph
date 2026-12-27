package inference

import (
	"context"
	"fmt"
	"maps"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

// MemberKey identifies a lookup before filtering by read, write or call.
// A synthetic selector has no token to publish, but still has a receiver and name.
type MemberKey struct {
	Receiver ir.ExpressionKey
	Selector ir.Span
	Name     string
}

func (m MemberKey) site() ir.SourceLocation {
	return ir.SourceLocation{Path: m.Receiver.Path, Span: m.Selector}
}

type MemberRule func(ir.Type, string) (ir.Selection, error)

// +spec=Resolve each selector once on stable receivers. A failed lookup
// publishes neither the pending operands nor earlier selections in the batch.
// +link=component://docs/compiler/analysis.md#固定点求解
func SolveMembers(ctx context.Context, g *ir.Graph, roots []MemberKey, rule TypeRule, member MemberRule) error {
	run := expressions{values: &g.Values}
	for _, root := range roots {
		if err := ctx.Err(); err != nil {
			return err
		}
		if g.Selections[root.site()].Known {
			continue
		}
		if _, ok := g.Values.Lookup(root.Receiver); !ok {
			run.schedule(root.Receiver)
		}
	}
	if err := run.solve(ctx, rule); err != nil {
		return err
	}
	pending := make(map[ir.SourceLocation]ir.Selection)
	for _, root := range roots {
		if err := ctx.Err(); err != nil {
			return err
		}
		site := root.site()
		if g.Selections[site].Known || pending[site].Known {
			continue
		}
		types := g.Values.Read(root.Receiver)
		if task := run.tasks[root.Receiver]; task != nil {
			types = task.State.types
		}
		if len(types) == 0 {
			continue
		}
		if len(types) != 1 {
			return fmt.Errorf("member %v requires a single receiver", root)
		}
		s, err := Select(&g.Values, types[0], root.Name, member)
		if err != nil {
			return err
		}
		if s.Known && root.Selector.End > root.Selector.Start {
			pending[site] = s
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	run.publish()
	maps.Copy(g.Selections, pending)
	return nil
}

// Select looks up a member of an already proven receiver. SDK results
// that identify the declaration directly need no lookup.
func Select(values *ir.ValueGraph, t ir.Type, name string, member MemberRule) (ir.Selection, error) {
	if err := values.Charge(1); err != nil {
		return ir.Selection{}, err
	}
	if t.IsUnknown() || t.Parameter.Owner.Path != "" && len(t.Layers) == 0 {
		return ir.Selection{}, nil
	}
	return lookup(values, t, name, member)
}

// +spec=Every constituent lookup consumes the same type budget as a plain receiver.
// A failed lookup cannot publish a partial set of branches.
// +link=component://docs/compiler/analysis.md#固定点求解
func lookup(values *ir.ValueGraph, t ir.Type, name string, member MemberRule) (ir.Selection, error) {
	s := ir.Selection{Receiver: t, Known: true}
	// An array of alternative elements has one outer receiver. Only
	// an unwrapped composition needs separate lookups for each branch.
	if t.Compound == nil || len(t.Layers) != 0 {
		selected, err := member(t, name)
		if err != nil {
			return ir.Selection{}, err
		}
		cost := len(selected.Members)
		if selected.Property != nil || selected.ExternalProperty {
			cost++
		}
		return selected, values.Charge(cost)
	}
	if !t.AllowsMember(name) {
		return s, nil
	}
	if err := values.Charge(len(t.Compound.Parts)); err != nil {
		return ir.Selection{}, err
	}
	s.ExternalCallable = t.Compound.Kind == ir.Union && len(t.Compound.Parts) > 0
	for _, part := range t.Compound.Parts {
		part.Confidence = part.Confidence.Weaker(t.Confidence)
		child, err := lookup(values, part, name, member)
		if err != nil || !child.Known {
			return ir.Selection{}, err
		}
		s.ExternalCallable = s.ExternalCallable && child.ExternalCallable
		s.Parts = append(s.Parts, child)
	}
	return s, nil
}
