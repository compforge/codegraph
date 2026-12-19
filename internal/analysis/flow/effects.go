package flow

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
)

// +spec=Instantiate a proven parameter store in the caller after argument
// evaluation. Never mutate cached syntax or connect the two bodies' CFGs.
// +link=component://docs/analysis.md#成员值流
func FindMemberFlow(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		v := g.Scope.Files[path].Values
		if v == nil || len(v.CallArguments)+len(v.MemberWrites) == 0 {
			continue
		}
		if err := g.ChargeFlow(len(v.CallArguments)); err != nil {
			return err
		}
		defs := g.Index.Reaching[path]
		var effects map[ir.Span]ir.MemberWrite
		for at, arg := range v.CallArguments {
			if _, live := defs.Uses[at]; !live {
				continue
			}
			callee := ir.SourceLocation{Path: path, Span: v.Values[arg.Call].Input}
			binding := g.Callables[callee]
			if err := g.ChargeFlow(len(binding.Targets)); err != nil {
				return err
			}
			if w, ok := argumentWrite(g, binding, v.Arguments[arg.Call], at); ok {
				if effects == nil {
					effects = map[ir.Span]ir.MemberWrite{}
				}
				w.Captured = arg.Captured
				effects[at] = w
			}
		}
		if len(effects)+len(v.MemberWrites) == 0 {
			continue
		}
		cfg := g.Flow[path]
		idx, err := indexMemberFlow(g, cfg, defs.Reachable, v, effects)
		if err != nil {
			return err
		}
		// Delay the continuation walk for immutable captures until a
		// reachable write can affect their members.
		added := 0
		for site, creation := range defs.Creations {
			point := creation.Point
			a := cfg.Blocks[point.Block].Accesses[point.Offset]
			if idx.Groups[a.Variable] == nil {
				continue
			}
			stable, err := stableAfter(g, cfg, point, a.Variable, idx)
			if err != nil {
				return err
			}
			if stable {
				idx.Loads[site] = point
				if len(defs.Uses[site].Sites) == 0 {
					added += len(creation.Definitions.Sites)
					if added > g.Remaining(limit) {
						return ir.ErrEvidenceLimit
					}
					defs.Uses[site] = creation.Definitions
				}
			}
		}
		defs.Members = idx
		g.RecordReaching(path, defs, added)
	}
	return ctx.Err()
}

// An ambiguous call can invalidate the previous value but cannot prove
// which value replaced it. Distinct affected keys require a wildcard.
func argumentWrite(g *ir.Graph, binding ir.CallableBinding, args []ir.Span, at ir.Span) (ir.MemberWrite, bool) {
	var effect ir.MemberWrite
	for _, target := range binding.Targets {
		owner := g.Scope.Files[target.Path]
		if !target.IsDeclaration() || owner.Values == nil {
			continue
		}
		write, ok := owner.Values.ParameterWrites[owner.Declarations[target.Declaration].NameSpan]
		if !ok || write.Receiver >= len(args) || args[write.Receiver] != at {
			continue
		}
		if effect.Receiver.End != 0 && effect.Name != write.Name {
			return ir.MemberWrite{Receiver: at}, true
		}
		effect = ir.MemberWrite{Receiver: at, Name: write.Name}
		if binding.SourceCount() == 1 && target.Confidence != ir.Speculative && write.Value < len(args) {
			effect.Source = args[write.Value]
		}
	}
	return effect, effect.Receiver.End != 0
}
