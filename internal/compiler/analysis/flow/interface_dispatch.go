package flow

import (
	"context"
	"fmt"
	"slices"

	"github.com/compforge/codegraph/internal/ir"
)

// A selector may have superseded the package function seen by the checker.
// Only an unambiguous direct call can inject a concrete implementation.
func interfaceInjection(in *ir.CheckedCallInputs, site *ir.CallSite, at ir.SourceLocation) ir.CheckedApplication {
	if len(site.Targets) != 1 {
		return ir.CheckedApplication{}
	}
	basis := site.Targets[0].Basis
	if basis != "imported_function" && basis != "package_function" {
		return ir.CheckedApplication{}
	}
	app := in.Applications[at]
	if app.Rejected {
		return ir.CheckedApplication{}
	}
	return app
}

type interfaceCandidate struct {
	method    ir.Ref
	injection ir.SourceLocation
	slot      *ir.InterfaceSlot
	testOnly  bool
}

type interfaceIndex struct {
	byMethod  map[ir.Ref][]interfaceCandidate
	remaining int
}

// +spec=Retain the first injection of each distinct specialization. Indexing
// is bounded by the remaining evidence, but only binding a call spends it.
// +link=component://docs/compiler/analysis.md#接口实参分派
func (x *interfaceIndex) add(ctx context.Context, at ir.SourceLocation, app ir.CheckedApplication, sets [][]ir.MethodImplementation) error {
	for i := range app.Slots {
		slot := &app.Slots[i]
		for _, pair := range sets[slot.MethodSet] {
			if err := ctx.Err(); err != nil {
				return err
			}
			testOnly := app.InTest || pair.TestOnly
			previous := x.byMethod[pair.Requirement]
			if slices.ContainsFunc(previous, func(old interfaceCandidate) bool {
				return old.method == pair.Implementation && old.testOnly == testOnly &&
					old.slot.ParameterInstance == slot.ParameterInstance &&
					old.slot.OpenParameterType == slot.OpenParameterType &&
					old.slot.ParameterOrigin == slot.ParameterOrigin
			}) {
				continue
			}
			if x.remaining <= 0 {
				return ir.ErrEdgeLimit
			}
			x.remaining--
			x.byMethod[pair.Requirement] = append(previous, interfaceCandidate{pair.Implementation, at, slot, testOnly})
		}
	}
	return nil
}

func interfaceCandidates(ctx context.Context, g *ir.Graph, paths []string, remaining int) (map[ir.Ref][]interfaceCandidate, error) {
	in := &g.Resolution.Inputs.Checked
	x := interfaceIndex{byMethod: make(map[ir.Ref][]interfaceCandidate), remaining: remaining}
	for _, path := range paths {
		for site, syntax := range g.CandidateCalls(g.Scope.Files[path]) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			at := ir.SourceLocation{Path: path, Span: syntax.Span}
			app := interfaceInjection(in, site, at)
			if err := x.add(ctx, at, app, in.MethodSets); err != nil {
				return nil, err
			}
		}
	}
	if in.Truncated {
		return nil, fmt.Errorf("inconsistent evidence allowance for truncated interface inputs")
	}
	return x.byMethod, ctx.Err()
}

// DispatchInterfaces joins observed method sets with direct contract calls.
// +spec=Keep the contract target. An argument makes its implementation possible
// without proving which concrete value reached this call.
// +link=component://docs/compiler/analysis.md#接口实参分派
func DispatchInterfaces(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	byMethod, err := interfaceCandidates(ctx, g, paths, g.Remaining(limit))
	if err != nil || len(byMethod) == 0 {
		return err
	}
	for _, path := range paths {
		f := g.Scope.Files[path]
		for i := range g.Calls[path] {
			if err := ctx.Err(); err != nil {
				return err
			}
			site := &g.Calls[path][i]
			seen := map[ir.Ref]bool{}
			for _, direct := range site.Targets {
				candidates := byMethod[direct.Target]
				if len(candidates) == 0 {
					continue
				}
				app := g.Resolution.Inputs.Checked.Applications[ir.SourceLocation{Path: path, Span: f.Calls[site.Ordinal].Span}]
				for _, candidate := range candidates {
					if err := ctx.Err(); err != nil {
						return err
					}
					if seen[candidate.method] || !candidate.matchesReceiver(app) {
						continue
					}
					seen[candidate.method] = true
					injection := candidate.injection
					proof := ir.UseBinding{Target: candidate.method, Evidence: ir.Evidence{Confidence: ir.Speculative, Basis: "interface_argument", Location: &injection}}
					if err := g.BindCall(site, limit, proof); err != nil {
						return err
					}
				}
			}
		}
	}
	return ctx.Err()
}

func (c interfaceCandidate) matchesReceiver(app ir.CheckedApplication) bool {
	slot := c.slot
	if slot.ParameterInstance == 0 || c.testOnly && !app.InTest {
		return false
	}
	for _, recv := range app.Receivers {
		switch {
		case recv.Instance == slot.ParameterInstance:
			return true
		case slot.OpenParameterType != 0 && recv.Instance == slot.OpenParameterType:
			if slot.ParameterOrigin.Path != "" && recv.ParameterOrigin == slot.ParameterOrigin {
				return true
			}
		case app.InTest && !c.testOnly && recv.ProductionInstance == slot.ParameterInstance:
			return true
		}
	}
	return false
}
