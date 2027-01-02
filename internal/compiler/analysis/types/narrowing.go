package types

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
)

// NarrowReceivers projects a positively tested class value to its instance.
// +link=component://docs/compiler/analysis.md#控制流与类型收窄
func NarrowReceivers(ctx context.Context, g *ir.Graph, paths []string, _ int) error {
	for _, path := range paths {
		var instances map[ir.Span]ir.Type
		for site, cond := range g.Preparation.Conditions[path] {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := g.Values.Charge(len(cond)); err != nil {
				return err
			}
			for _, p := range cond {
				if !p.Positive || p.Target == nil {
					continue
				}
				instance := *p.Target
				if instance.Intrinsic != "" && hasReceiverSource(g, ir.SourceLocation{Path: path, Span: site}) {
					continue
				}
				instance.Layers = nil
				instance.Confidence = instance.Confidence.Weaker(ir.Constrained)
				if instances == nil {
					instances = make(map[ir.Span]ir.Type)
				}
				instances[site] = instance
			}
		}
		if len(instances) > 0 {
			g.Preparation.Narrowed[path] = instances
		}
	}
	return ctx.Err()
}

// +spec=A builtin class test can supply a missing receiver, but cannot
// replace a more specific subclass or a value still awaiting inference.
// +link=component://docs/compiler/analysis.md#控制流与类型收窄
func hasReceiverSource(g *ir.Graph, at ir.SourceLocation) bool {
	decl := g.Resolution.Names.At(at).ValueSite
	flow := g.Scope.Files[decl.Path].Values
	return flow.HasOperand(decl.Span) || len(g.ValueSources(at)) != 0
}
