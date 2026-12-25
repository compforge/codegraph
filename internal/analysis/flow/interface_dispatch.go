package flow

import (
	"context"
	"slices"

	"github.com/compforge/codegraph/internal/ir"
)

type dispatchCandidate struct {
	argument *ir.InterfaceArgument
	method   ir.Ref
	testOnly bool
}

// DispatchInterfaces joins observed method sets with direct contract calls.
// +spec=Keep the contract target. An argument makes its implementation possible
// without proving which concrete value reached this call.
// +link=component://docs/analysis.md#接口实参分派
func DispatchInterfaces(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	input := g.InterfaceDispatch
	g.InterfaceDispatch = ir.InterfaceDispatch{}
	byMethod := make(map[ir.Ref][]dispatchCandidate)
	count := 0
	for i := range input.Arguments {
		if err := ctx.Err(); err != nil {
			return err
		}
		arg := &input.Arguments[i]
		for _, pair := range arg.Methods {
			if err := ctx.Err(); err != nil {
				return err
			}
			candidate := dispatchCandidate{arg, pair.Implementation, arg.TestOnly || pair.TestOnly}
			previous := byMethod[pair.Requirement]
			// Keep the first observation of the same specialization and scope.
			if slices.ContainsFunc(previous, func(old dispatchCandidate) bool {
				return old.method == candidate.method && old.testOnly == candidate.testOnly &&
					old.argument.ParameterInstance == arg.ParameterInstance &&
					old.argument.OpenParameterType == arg.OpenParameterType &&
					old.argument.ParameterOrigin == arg.ParameterOrigin
			}) {
				continue
			}
			if count >= g.Remaining(limit) {
				return ir.ErrEdgeLimit
			}
			byMethod[pair.Requirement] = append(previous, candidate)
			count++
		}
	}
	for _, path := range paths {
		for _, call := range input.Calls[path] {
			if err := ctx.Err(); err != nil {
				return err
			}
			site := &g.Calls[path][call.CallIndex]
			seen := map[ir.Ref]bool{}
			for _, direct := range site.Targets {
				for _, candidate := range byMethod[direct.Target] {
					if err := ctx.Err(); err != nil {
						return err
					}
					if seen[candidate.method] || !candidate.matches(call) {
						continue
					}
					seen[candidate.method] = true
					// A retained proof must not keep the argument table alive.
					injection := candidate.argument.Site
					proof := ir.UseBinding{Target: candidate.method, Confidence: ir.Speculative, Basis: "interface_argument", Location: &injection}
					if err := g.BindCall(site, limit, proof); err != nil {
						return err
					}
				}
			}
		}
	}
	return ctx.Err()
}

func (candidate dispatchCandidate) matches(call ir.InterfaceCall) bool {
	arg := candidate.argument
	if arg.ParameterInstance == 0 || candidate.testOnly && !call.InTest {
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
		case call.InTest && !candidate.testOnly && recv.ProductionInstance == arg.ParameterInstance:
			return true
		}
	}
	return false
}
