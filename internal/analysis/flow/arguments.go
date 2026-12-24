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
			at := ir.SourceLocation{Path: path, Span: call.Span}
			if err := VisitArguments(g, at, site.Targets[0].Target, func(entry ir.SourceLocation, b ir.ArgumentBinding) error {
				return g.BindArgument(entry, b, limit)
			}); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}

// VisitArguments applies the same positional and document rules to
// potential write effects and to published argument bindings.
func VisitArguments(g *ir.Graph, at ir.SourceLocation, target ir.Ref, visit func(ir.SourceLocation, ir.ArgumentBinding) error) error {
	test := slices.Contains(g.Scope.DocumentTags[at.Path], pkg.TestTag)
	owner := g.Scope.Files[target.Path]
	if !target.IsDeclaration() || owner.Values == nil {
		return nil
	}
	name := owner.Declarations[target.Declaration].NameSpan
	// Test arguments cannot inject callbacks into production code.
	if test && !slices.Contains(g.Scope.DocumentTags[target.Path], pkg.TestTag) {
		return nil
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
		if err := visit(entry, b); err != nil {
			return err
		}
	}
	return nil
}
