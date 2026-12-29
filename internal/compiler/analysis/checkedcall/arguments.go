package checkedcall

import (
	"context"
	"fmt"
	"slices"

	"github.com/compforge/codegraph/internal/compiler/analysis/flow"
	"github.com/compforge/codegraph/internal/ir"
)

// +spec=Only a checked assignment to a unique package function supplies
// an interface argument. Callback bindings spend evidence before method
// candidates are admitted, but do not reduce the slot allowance.
// +link=component://docs/compiler/analysis.md#接口实参分派
func Arguments(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	slotLimit := g.Remaining(limit)
	if err := flow.BindArguments(ctx, g, paths, limit); err != nil {
		return err
	}
	candidateLimit := g.Remaining(limit)
	var dispatch ir.InterfaceDispatch
	for _, path := range paths {
		for site, syntax := range g.CandidateCalls(g.Scope.Files[path]) {
			if err := ctx.Err(); err != nil {
				return err
			}
			if len(site.Targets) != 1 {
				continue
			}
			call := site.Targets[0]
			if call.Basis != "imported_function" && call.Basis != "package_function" {
				continue
			}
			at := ir.SourceLocation{Path: path, Span: syntax.Span}
			app := g.Resolution.Inputs.Checked.Applications[at]
			if app.Rejected {
				continue
			}
			for _, slot := range app.Slots {
				if len(dispatch.Arguments) >= slotLimit {
					return ir.ErrEdgeLimit
				}
				arg := ir.InterfaceArgument{
					ArgumentBinding: ir.ArgumentBinding{Site: at, Callee: call.Target, Slot: slot.Slot},
					ParameterType:   slot.ParameterType, ArgumentType: slot.ArgumentType,
					ParameterInstance: slot.ParameterInstance, OpenParameterType: slot.OpenParameterType,
					ParameterOrigin: slot.ParameterOrigin, TestOnly: app.InTest,
					Methods: g.Resolution.Inputs.Checked.MethodSets[slot.MethodSet],
				}
				if err := dispatch.AddArgument(ctx, arg, candidateLimit); err != nil {
					return err
				}
			}
		}
	}
	if g.Resolution.Inputs.Checked.Truncated {
		return fmt.Errorf("inconsistent evidence allowance for truncated interface inputs")
	}
	if dispatch.CandidateCount > 0 {
		dispatch.Calls = make(map[string][]ir.InterfaceCall)
		for _, path := range paths {
			f := g.Scope.Files[path]
			for i, site := range g.Calls[path] {
				if err := ctx.Err(); err != nil {
					return err
				}
				if !slices.ContainsFunc(site.Targets, func(p ir.UseBinding) bool { return len(dispatch.ByMethod[p.Target]) != 0 }) {
					continue
				}
				at := ir.SourceLocation{Path: path, Span: f.Calls[site.Ordinal].Span}
				app := g.Resolution.Inputs.Checked.Applications[at]
				if len(app.Receivers) > 0 {
					call := ir.InterfaceCall{CallIndex: i, InTest: app.InTest, Receivers: app.Receivers}
					dispatch.Calls[path] = append(dispatch.Calls[path], call)
				}
			}
		}
	}
	g.Resolution.InterfaceDispatch = dispatch
	return ctx.Err()
}
