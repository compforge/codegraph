package flow

import (
	"context"
	"slices"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +spec=Record every observed direct call, including a missing operand.
// Dropping an unknown slot would make the remaining callers look complete.
// +link=component://docs/analysis.md#跨函数值流
func BindArguments(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	for _, path := range paths {
		f := g.Scope.Files[path]
		test := slices.Contains(g.Scope.DocumentTags[path], pkg.TestTag)
		if f.Values == nil {
			continue
		}
		for site, call := range g.CandidateCalls(f) {
			if err := ctx.Err(); err != nil {
				return err
			}
			if len(site.Targets) != 1 || site.Targets[0].Confidence == ir.Speculative {
				continue
			}
			target := site.Targets[0].Target
			owner := g.Scope.Files[target.Path]
			if !target.IsDeclaration() || owner.Values == nil {
				continue
			}
			name := owner.Declarations[target.Declaration].NameSpan
			at := ir.SourceLocation{Path: path, Span: call.Span}
			if fn, ok := g.Flow[target.Path].Functions[name]; ok && !fn.MayOmitValue && !fn.Async {
				if err := g.BindResult(at, target, limit); err != nil {
					return err
				}
			}
			// A test caller can consume a result without injecting callbacks
			// into the implementation dependencies of production code.
			if test && !slices.Contains(g.Scope.DocumentTags[target.Path], pkg.TestTag) {
				continue
			}
			params := owner.Values.ParameterSites[name]
			if err := g.ChargeFlow(len(params)); err != nil {
				return err
			}
			for slot, param := range params {
				if param.End == 0 {
					continue
				}
				entry := ir.SourceLocation{Path: target.Path, Span: param}
				b := ir.ArgumentBinding{Site: at, Callee: target, Slot: slot}
				if err := g.BindArgument(entry, b, limit); err != nil {
					return err
				}
			}
		}
	}
	return ctx.Err()
}
