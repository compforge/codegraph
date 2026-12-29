package flow

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
)

// DispatchInterfaces joins observed method sets with direct contract calls.
// +spec=Keep the contract target. An argument makes its implementation possible
// without proving which concrete value reached this call.
// +link=component://docs/compiler/analysis.md#接口实参分派
func DispatchInterfaces(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	input := g.Resolution.InterfaceDispatch
	g.Resolution.InterfaceDispatch = ir.InterfaceDispatch{}
	if err := ctx.Err(); err != nil {
		return err
	}
	if input.CandidateCount > g.Remaining(limit) {
		return ir.ErrEdgeLimit
	}
	for _, path := range paths {
		for _, call := range input.Calls[path] {
			if err := ctx.Err(); err != nil {
				return err
			}
			site := &g.Calls[path][call.CallIndex]
			seen := map[ir.Ref]bool{}
			for _, direct := range site.Targets {
				for _, candidate := range input.ByMethod[direct.Target] {
					if err := ctx.Err(); err != nil {
						return err
					}
					arg := &input.Arguments[candidate.ArgumentIndex]
					if seen[candidate.Method] || !matchesReceiver(arg, candidate.TestOnly, call) {
						continue
					}
					seen[candidate.Method] = true
					// A retained proof must not keep the argument table alive.
					injection := arg.Site
					proof := ir.UseBinding{Target: candidate.Method, Confidence: ir.Speculative, Basis: "interface_argument", Location: &injection}
					if err := g.BindCall(site, limit, proof); err != nil {
						return err
					}
				}
			}
		}
	}
	return ctx.Err()
}

func matchesReceiver(arg *ir.InterfaceArgument, testOnly bool, call ir.InterfaceCall) bool {
	if arg.ParameterInstance == 0 || testOnly && !call.InTest {
		return false
	}
	for _, recv := range call.Receivers {
		switch {
		case recv.Instance == arg.ParameterInstance:
			return true
		case arg.OpenParameterType != 0 && recv.Instance == arg.OpenParameterType:
			if arg.ParameterOrigin.Path != "" && recv.ParameterOrigin == arg.ParameterOrigin {
				return true
			}
		case call.InTest && !testOnly && recv.ProductionInstance == arg.ParameterInstance:
			return true
		}
	}
	return false
}
