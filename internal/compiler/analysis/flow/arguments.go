package flow

import (
	"context"
	"slices"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +spec=Record every observed direct call, including a missing operand.
// Dropping an unknown slot would make the remaining callers look complete.
// +link=component://docs/compiler/analysis.md#跨函数值流
func BindArguments(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	for _, path := range paths {
		f := g.Scope.Files[path]
		if f.Values == nil {
			continue
		}
		for site, call := range g.CandidateCalls(f) {
			if err := ctx.Err(); err != nil {
				return err
			}
			target, ok := ir.SingleCallee(site.Targets)
			if !ok {
				continue
			}
			at := ir.SourceLocation{Path: path, Span: call.Span}
			params, err := CallParameters(g, at, target)
			if err != nil {
				return err
			}
			if err := g.BindArguments(target, at, params, limit); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}

// CallParameters applies the same positional and document rules to
// potential write effects and to published argument bindings.
func CallParameters(g *ir.Graph, at ir.SourceLocation, target ir.Ref) ([]ir.Span, error) {
	test := slices.Contains(g.Scope.DocumentTags[at.Path], pkg.TestTag)
	owner := g.Scope.Files[target.Path]
	if !target.IsDeclaration() || owner.Values == nil {
		return nil, nil
	}
	name := owner.Declarations[target.Declaration].NameSpan
	// Test arguments cannot inject callbacks into production code.
	if test && !slices.Contains(g.Scope.DocumentTags[target.Path], pkg.TestTag) {
		return nil, nil
	}
	params := owner.Values.ParameterSites[name]
	return params, g.ChargeFlow(len(params))
}
