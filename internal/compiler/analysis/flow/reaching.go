package flow

import (
	"context"
	"slices"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg/resource"
)

type definitionState map[ir.FlowVariable]ir.DefinitionSet

// DefinitionPass solves one document at a time. Languages may supply
// call effects and refine the resulting accesses before solving.
type DefinitionPass struct {
	Effect CallEffect
	// Refinement may filter accesses within each independent CFG body.
	// It must depend only on this document and the lowered graph.
	// Cross-document effects enter through Effect.
	Refine func(context.Context, *ir.Graph, string, ir.ControlFlow) error
}

func FindReachingDefinitions(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	return DefinitionPass{}.Run(ctx, g, paths, limit)
}

// Run is the final consumer of structured flow for this language unit.
// Early receiver queries use Ensure while other files may still read it.
// +link=component://docs/resource.md#控制流图的生命周期
func (pass DefinitionPass) Run(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	if err := pass.Ensure(ctx, g, paths, limit); err != nil {
		return err
	}
	g.ReleaseStructuredFlow(paths)
	return nil
}

// +spec=The reaching result, including an empty result, is the completion
// marker. A CFG is temporary unless guard binding still needs its edges.
// +link=component://docs/resource.md#控制流图的生命周期
func (pass DefinitionPass) Ensure(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, ready := g.Reaching[path]; ready {
			continue
		}
		if len(g.Scope.Files[path].StructuredFlow) == 0 {
			continue
		}
		if err := pass.runDocument(ctx, g, path, limit); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func (pass DefinitionPass) runDocument(ctx context.Context, g *ir.Graph, path string, limit int) error {
	flow := documentFlow{graph: g, path: path, pass: pass}
	if err := flow.Analyze(ctx); err != nil {
		return err
	}
	defer flow.Release()
	if err := flow.solve(ctx, limit); err != nil {
		return err
	}
	// Only the summaries and still-needed guards outlive this document.
	g.RecordFunctionSummaries(path, flow.summaries)
	if flow.cfg.HasGuards() {
		g.Preparation.GuardFlows[path] = flow.cfg
	}
	return nil
}

var (
	_ resource.Analyzer = (*documentFlow)(nil)
	_ resource.Resource = (*documentFlow)(nil)
)

type documentFlow struct {
	graph *ir.Graph
	path  string
	pass  DefinitionPass

	effects   []ir.CallWrite
	cfg       ir.ControlFlow
	summaries []*ir.FunctionSummary
	ready     bool
}

func (f *documentFlow) Analyze(ctx context.Context) error {
	if err := ctx.Err(); err != nil || f.ready {
		return err
	}
	var effects []ir.CallWrite
	effect := f.pass.Effect
	if effect != nil && f.graph.Preparation.Incremental.Reaching != nil {
		effect = func(path string, site ir.Span) (ir.FlowAccess, bool, error) {
			write, found, err := f.pass.Effect(path, site)
			if found {
				effects = append(effects, ir.CallWrite{Site: site, Write: write})
			}
			return write, found, err
		}
	}
	cfg, summaries, err := lower(ctx, f.graph, f.path, effect)
	if err != nil {
		return err
	}
	if refine := f.pass.Refine; refine != nil {
		if err := refine(ctx, f.graph, f.path, cfg); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	f.cfg, f.summaries, f.effects, f.ready = cfg, summaries, effects, true
	return nil
}

func (f *documentFlow) Release() {
	f.cfg, f.summaries, f.effects, f.ready = ir.ControlFlow{}, nil, nil, false
}

// solve reuses the document-local fixed point within one growing request.
// +spec=Recheck all call effects after rebinding. Identical effects on immutable
// document facts at the same level give the same definition problem.
// +link=component://docs/resource.md#跨批次复用到达定义
func (f *documentFlow) solve(ctx context.Context, limit int) error {
	g, path := f.graph, f.path
	cache := g.Preparation.Incremental.Reaching
	if cache == nil {
		return solveDefinitions(ctx, g, path, f.cfg, limit)
	}
	if prior, ok := cache[path]; ok && slices.Equal(prior.Effects, f.effects) {
		if err := g.ChargeFlow(prior.Steps); err != nil {
			return err
		}
		if prior.Proofs > g.Remaining(limit) {
			return ir.ErrEvidenceLimit
		}
		g.RecordReaching(path, prior.Result, prior.Proofs)
		return nil
	}
	before, remaining := g.FlowSteps, g.Remaining(limit)
	if err := solveDefinitions(ctx, g, path, f.cfg, limit); err != nil {
		return err
	}
	cache[path] = ir.ReachingSolution{
		Effects: f.effects, Result: g.Reaching[path],
		Steps: g.FlowSteps - before, Proofs: remaining - g.Remaining(limit),
	}
	return nil
}

// +spec=A store replaces all earlier definitions of the name. At a join take
// the union of definitions from continuing paths, including absent values.
// +link=component://docs/compiler/README.md
// +case=component://tests/semantics/python_import_bindings_test.go
func solveDefinitions(ctx context.Context, g *ir.Graph, path string, flow ir.ControlFlow, limit int) error {
	exposed, err := exposedReads(g, flow)
	if err != nil {
		return err
	}
	inputs, err := solveForward(ctx, g, flow, forwardAnalysis[definitionState]{
		transfer: func(s definitionState, b ir.BasicBlock) { s.apply(b, exposed, nil) },
		join:     definitionState.join,
	})
	if err != nil {
		return err
	}
	result := ir.ReachingDefinitions{Uses: make(map[ir.Span]ir.DefinitionSet)}
	remaining := g.Remaining(limit)
	proofs := 0
	for at, state := range inputs {
		if state == nil {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		state.apply(flow.Blocks[at], nil, func(a ir.FlowAccess, defs ir.DefinitionSet) {
			if a.Snapshot {
				if result.Snapshots == nil {
					result.Snapshots = make(map[ir.FlowAccess]ir.DefinitionSet)
				}
				result.Snapshots[a] = defs
			} else {
				result.Uses[a.Span] = defs
			}
		})
		if at == flow.Exit {
			result.Exit = make(map[string]ir.DefinitionSet)
			for variable, defs := range state {
				if variable.Scope == 0 && variable.Receiver.End == 0 {
					result.Exit[variable.Name] = defs
				}
			}
		}
	}
	for _, defs := range result.Uses {
		proofs += len(defs.Sites)
		if proofs > remaining {
			return ir.ErrEvidenceLimit
		}
	}
	for _, defs := range result.Snapshots {
		proofs += len(defs.Sites)
		if proofs > remaining {
			return ir.ErrEvidenceLimit
		}
	}
	result.NoNormalExit = result.Exit == nil
	if err := ctx.Err(); err != nil {
		return err
	}
	g.RecordReaching(path, result, proofs)
	return nil
}

// +spec=Only upward-exposed reads need incoming definitions. A load
// before the first local store can consume a predecessor's value,
// including a loop back edge. Module bindings also feed the exit index.
// +link=component://docs/compiler/analysis.md#到达定义
func exposedReads(g *ir.Graph, flow ir.ControlFlow) (map[ir.FlowVariable]bool, error) {
	exposed := make(map[ir.FlowVariable]bool)
	written := make(map[ir.FlowVariable]int)
	for i, b := range flow.Blocks {
		if err := g.ChargeFlow(1 + len(b.Accesses)); err != nil {
			return nil, err
		}
		for _, a := range b.Accesses {
			if a.Variable.Scope == 0 {
				continue
			}
			switch a.Kind {
			case ir.StoreName, ir.DeleteName:
				written[a.Variable] = i + 1
			case ir.LoadName:
				if written[a.Variable] != i+1 {
					exposed[a.Variable] = true
				}
			}
		}
	}
	return exposed, nil
}

func (s definitionState) apply(block ir.BasicBlock, exposed map[ir.FlowVariable]bool, record func(ir.FlowAccess, ir.DefinitionSet)) {
	if block.Barrier == ir.InvalidateAll {
		clear(s)
	}
	for _, name := range block.UnknownWrites {
		s[name] = ir.DefinitionSet{MayBeUnbound: true}
	}
	for _, a := range block.Accesses {
		// Replay every access when materializing the final per-site facts.
		if exposed != nil && a.Variable.Scope != 0 && !exposed[a.Variable] {
			continue
		}
		switch a.Kind {
		case ir.StoreName:
			s[a.Variable] = ir.DefinitionSet{Sites: []ir.Span{a.Span}}
		case ir.DeleteName:
			s[a.Variable] = ir.DefinitionSet{MayBeUnbound: true}
		case ir.LoadName:
			if record != nil {
				defs, ok := s[a.Variable]
				if !ok {
					defs.MayBeUnbound = true
				}
				record(a, defs)
			}
		}
	}
}

func (s definitionState) join(other definitionState, g *ir.Graph) (bool, error) {
	changed := false
	for name, defs := range s {
		if _, ok := other[name]; !ok && !defs.MayBeUnbound {
			defs.MayBeUnbound = true
			s[name] = defs
			changed = true
		}
	}
	for name, right := range other {
		left, ok := s[name]
		if !ok {
			right.MayBeUnbound = true
			s[name] = right
			changed = true
			continue
		}
		if right.MayBeUnbound && !left.MayBeUnbound {
			left.MayBeUnbound = true
			changed = true
		}
		// Block inputs share immutable site lists. The edge traversal
		// already charged for this entry. Only scan distinct lists.
		shared := len(left.Sites) == len(right.Sites) && len(left.Sites) > 0 && &left.Sites[0] == &right.Sites[0]
		if len(right.Sites) > 0 && !shared {
			if err := g.ChargeFlow(len(left.Sites) + len(right.Sites)); err != nil {
				return false, err
			}
			if !slices.Equal(left.Sites, right.Sites) {
				// Other blocks can still share either input slice.
				sites := slices.Concat(left.Sites, right.Sites)
				slices.SortFunc(sites, func(a, b ir.Span) int {
					if a.Start != b.Start {
						return a.Start - b.Start
					}
					return a.End - b.End
				})
				sites = slices.Compact(sites)
				if len(sites) > len(left.Sites) {
					left.Sites = sites
					changed = true
				}
			}
		}
		s[name] = left
	}
	return changed, nil
}
