package flow

import (
	"context"
	"slices"

	"github.com/compforge/codegraph/internal/ir"
)

type capture struct {
	point ir.FlowPoint
	read  ir.FlowAccess
	defs  ir.DefinitionSet
}

// +spec=Captured storage can reuse the reaching definitions at creation
// only when all continuations preserve them. Never connect body entries.
// +link=component://docs/analysis.md#闭包捕获
func resolveCaptures(ctx context.Context, g *ir.Graph, path string, cfg ir.ControlFlow, captures []capture, result *ir.ReachingDefinitions) error {
	if len(captures) == 0 {
		return nil
	}
	values := g.Scope.Files[path].Values
	if values == nil {
		return nil
	}
	// Cleanup expansion may evaluate a closure on multiple continuations.
	// A single creation point cannot represent all of those states.
	retainCreations := len(result.Reachable) > 0 || cfg.HasGuards()
	count := map[ir.Span]int{}
	for _, c := range captures {
		count[c.read.Span]++
	}
	for _, c := range captures {
		site := c.read.Span
		local, reachable := result.Uses[site]
		if !reachable || count[site] != 1 || len(local.Sites) != 0 || c.defs.MayBeUnbound || len(c.defs.Sites) == 0 {
			continue
		}
		if retainCreations {
			if result.Creations == nil {
				result.Creations = map[ir.Span]ir.CaptureSite{}
			}
			result.Creations[site] = ir.CaptureSite{Point: c.point, Definitions: c.defs}
		}
		// Unchanged lexical aliases are already available from their declarations.
		if len(c.defs.Sites) == 1 && values.WriteSources[c.defs.Sites[0]].End == 0 {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		stable, err := stableAfter(g, cfg, c.point, c.read.Variable, result.Members)
		if err != nil {
			return err
		}
		if stable {
			result.Uses[site] = c.defs
		}
	}
	return nil
}

// +spec=Carry guards to a deferred read only from a unique creation
// point. A sibling writer can invalidate the binding independently of
// the creating body. Object guards also require an unmodified receiver.
// +link=component://docs/analysis.md#闭包捕获
func captureConditions(g *ir.Graph, path string, read ir.FlowAccess, cond ir.FlowCondition) (ir.FlowCondition, error) {
	defs := g.Index.Reaching[path]
	creation, ok := defs.Creations[read.Span]
	if !ok || g.Scope.Files[path].Values.CapturedWrites[read.Variable] {
		return nil, nil
	}
	if err := g.ChargeFlow(len(cond)); err != nil {
		return nil, err
	}
	if defs.Members.Groups[read.Variable] != nil {
		// An alias may change a field without changing the outer category.
		var root ir.FlowCondition
		for _, p := range cond {
			if p.Path == "" && p.Member == "" {
				root = append(root, p)
			}
		}
		cond = root
	}
	if len(cond) == 0 {
		return nil, nil
	}
	stable, err := stableAfter(g, g.Flow[path], creation.Point, read.Variable, defs.Members)
	if err != nil || !stable {
		return nil, err
	}
	return cond, nil
}

// A back edge can revisit the prefix of the creation block. Only the
// first visit starts after creation, all later visits start at entry.
func stableAfter(g *ir.Graph, cfg ir.ControlFlow, at ir.FlowPoint, variable ir.FlowVariable, members ir.MemberFlow) (bool, error) {
	at.Offset++
	work := []ir.FlowPoint{at}
	seen := map[int]bool{}
	for len(work) > 0 {
		last := len(work) - 1
		p := work[last]
		work = work[:last]
		b := cfg.Blocks[p.Block]
		if err := g.ChargeFlow(1 + len(b.Accesses) - p.Offset + len(b.UnknownWrites) + len(b.Successors)); err != nil {
			return false, err
		}
		if p.Offset == 0 && (b.Barrier == ir.InvalidateAll || slices.Contains(b.UnknownWrites, variable)) {
			return false, nil
		}
		for _, a := range b.Accesses[p.Offset:] {
			if a.Kind == ir.StoreMember && members.Groups[variable] != nil && members.Groups[variable] == members.Groups[a.Variable] {
				return false, nil
			}
			if a.Variable == variable && (a.Kind == ir.StoreName || a.Kind == ir.DeleteName) {
				return false, nil
			}
		}
		for _, edge := range b.Successors {
			if !seen[edge.To] {
				work = append(work, ir.FlowPoint{Block: edge.To})
				seen[edge.To] = true
			}
		}
	}
	return true, nil
}
