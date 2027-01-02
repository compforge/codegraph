package flow

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=A join preserves a missing value, and a later store begins a new definition.
func TestReachingDefinitions(t *testing.T) {
	first, second := ir.Span{Start: 1, End: 2}, ir.Span{Start: 3, End: 4}
	before, after := ir.Span{Start: 5, End: 6}, ir.Span{Start: 7, End: 8}
	var flow ir.ControlFlow
	start := flow.Entry()
	name := ir.FlowVariable{Name: "f"}
	flow.Access(start, name, first, ir.StoreName)
	yes, no := flow.Split(start, ir.Span{}, nil, true)
	flow.Access(yes, name, ir.Span{}, ir.DeleteName)
	flow.Exit = flow.Join(yes, no)
	flow.Access(flow.Exit, name, before, ir.LoadName)
	flow.Access(flow.Exit, name, second, ir.StoreName)
	flow.Access(flow.Exit, name, after, ir.LoadName)
	for _, tc := range []struct {
		name         string
		steps, limit int
		want         error
	}{
		{"complete", 100, 2, nil}, {"evidence", 100, 1, ir.ErrEvidenceLimit}, {"steps", 1, 2, &ir.LimitError{Resource: "FlowSteps"}}, {"cancel", 100, 2, context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.want == context.Canceled {
				cancel()
			}
			g := ir.NewGraph(ir.AnalysisScope{}, ir.Limits{FlowSteps: tc.steps})

			err := solveDefinitions(ctx, g, "file", flow, tc.limit)
			if want, check := tc.want.(*ir.LimitError); check {
				var limit *ir.LimitError
				if !errors.As(err, &limit) || limit.Resource != want.Resource {
					t.Fatalf("got %v, want %s limit", err, want.Resource)
				}
			} else if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			result, ok := g.Reaching["file"]
			if tc.want != nil {
				if ok {
					t.Fatal("partial definitions installed")
				}
				return
			}
			a, b := result.Uses[before], result.Uses[after]
			if !a.MayBeUnbound || !slices.Equal(a.Sites, []ir.Span{first}) || b.MayBeUnbound || !slices.Equal(b.Sites, []ir.Span{second}) {
				t.Fatalf("unexpected definitions %+v", result)
			}
		})
	}
}

// +case=An unreachable write contributes no evidence. A loop read before
// a store must include the back edge even when the block output is stable.
func TestReachingFixedPoint(t *testing.T) {
	var flow ir.ControlFlow
	v := ir.FlowVariable{Name: "f"}
	first, second, read := ir.Span{Start: 1, End: 2}, ir.Span{Start: 3, End: 4}, ir.Span{Start: 5, End: 6}
	entry := flow.Entry()
	flow.Access(entry, v, first, ir.StoreName)
	head := flow.Next(entry)
	flow.Access(head, v, read, ir.LoadName)
	flow.Access(head, v, second, ir.StoreName)
	dead := flow.Next(-1)
	flow.Access(dead, v, ir.Span{Start: 7, End: 8}, ir.StoreName)
	flow.Connect(dead, head)
	flow.Connect(head, head)
	flow.Exit = -1
	g := ir.NewGraph(ir.AnalysisScope{}, ir.Limits{FlowSteps: 100})

	if err := solveDefinitions(t.Context(), g, "app", flow, 2); err != nil {
		t.Fatal(err)
	}
	got := g.Reaching["app"]
	if !got.NoNormalExit || !slices.Equal(got.Uses[read].Sites, []ir.Span{first, second}) || g.ProofCount() != 2 {
		t.Fatalf("unexpected loop evidence: %+v, proofs=%d", got, g.ProofCount())
	}
}

// +case=Reusing an immutable list avoids a second scan. The other path
// can still make the binding incomplete, even with identical sites.
// +link=component://docs/compiler/analysis.md#到达定义
func TestSharedDefinitionsAtJoin(t *testing.T) {
	g := ir.NewGraph(ir.AnalysisScope{}, ir.Limits{FlowSteps: 1})
	x := ir.FlowVariable{Name: "x"}
	sites := []ir.Span{{Start: 1, End: 2}}
	left := definitionState{x: {Sites: sites}}
	right := definitionState{x: {Sites: sites, MayBeUnbound: true}}
	changed, err := left.join(right, g)
	if err != nil || !changed || !left[x].MayBeUnbound || !slices.Equal(left[x].Sites, sites) {
		t.Fatalf("shared join: %v, %v", left, err)
	}
	right[x] = ir.DefinitionSet{Sites: []ir.Span{{Start: 3, End: 4}}}
	var limit *ir.LimitError
	if _, err := left.join(right, g); !errors.As(err, &limit) || limit.Resource != "FlowSteps" {
		t.Fatalf("distinct sites must consume budget: %v", err)
	}
}

// +case=Local definitions survive sparse propagation, but a separate
// function entry cannot inherit a value from its enclosing body.
// +link=component://docs/compiler/analysis.md#闭包捕获
func TestIndependentDefinitions(t *testing.T) {
	const path = "file"
	var cfg ir.ControlFlow
	x := ir.FlowVariable{Name: "x", Scope: 1}
	y := ir.FlowVariable{Name: "y", Scope: 1}
	write := ir.Span{Start: 1, End: 2}
	rhs := ir.Span{Start: 3, End: 4}
	local := ir.Span{Start: 5, End: 6}
	read := ir.Span{Start: 7, End: 8}
	deferred := ir.Span{Start: 9, End: 10}
	entry := cfg.Entry()
	cfg.Access(entry, x, write, ir.StoreName)
	cfg.Access(entry, y, local, ir.StoreName)
	cfg.Access(entry, y, read, ir.LoadName)
	cfg.Exit = cfg.Next(entry)
	outer := ir.Span{Start: 11, End: 12}
	cfg.Access(cfg.Exit, x, outer, ir.LoadName)
	cfg.Access(cfg.Entry(), x, deferred, ir.LoadName)
	values := &ir.ValueFlow{WriteSources: map[ir.Span]ir.Span{write: rhs}}
	scope := ir.AnalysisScope{Files: map[string]ir.Facts{path: {Path: path, Values: values}}}
	g := ir.NewGraph(scope, ir.Limits{FlowSteps: 200})

	if err := solveDefinitions(t.Context(), g, path, cfg, 2); err != nil {
		t.Fatal(err)
	}
	if got := g.ValueSources(ir.SourceLocation{Path: path, Span: outer}); !slices.Equal(got, []ir.Span{rhs}) {
		t.Fatalf("outer sources = %v", got)
	}
	if got := g.Reaching[path].Uses[deferred]; !got.MayBeUnbound || len(got.Sites) != 0 {
		t.Fatalf("independent entry inherited an outer definition: %+v", got)
	}
	if got := g.Reaching[path].Uses[read]; got.MayBeUnbound || !slices.Equal(got.Sites, []ir.Span{local}) {
		t.Fatalf("local definitions = %+v", got)
	}
	// Exhaust the budget on the last propagation step.
	bounded := ir.NewGraph(scope, ir.Limits{FlowSteps: g.FlowSteps - 1})

	var limit *ir.LimitError
	err := solveDefinitions(t.Context(), bounded, path, cfg, 2)
	if !errors.As(err, &limit) || limit.Resource != "FlowSteps" || len(bounded.Reaching) != 0 {
		t.Fatalf("partial definitions on exhaustion: %v, %v", err, bounded.Reaching)
	}
	exposed, err := exposedReads(g, cfg)
	if err != nil || !exposed[x] || exposed[y] {
		t.Fatalf("exposed reads = %v, %v", exposed, err)
	}
}

// +case=Replaying a store on the first branch leaves the last branch's
// input intact. Only the writing branch needs a private copy.
// +link=component://docs/compiler/README.md#数据流求解
func TestReachingSiblingInputs(t *testing.T) {
	var flow ir.ControlFlow
	entry := flow.Entry()
	x := ir.FlowVariable{Name: "x"}
	original := ir.Span{Start: 1, End: 2}
	read := ir.Span{Start: 5, End: 6}
	flow.Access(entry, x, original, ir.StoreName)
	left, right := flow.Split(entry, ir.Span{}, nil, true)
	flow.Access(left, x, ir.Span{Start: 3, End: 4}, ir.StoreName)
	flow.Access(right, x, read, ir.LoadName)
	flow.Exit = right

	// Six exposure steps, six block steps, two edges and one replay copy.
	g := ir.NewGraph(ir.AnalysisScope{}, ir.Limits{FlowSteps: 15})

	if err := solveDefinitions(t.Context(), g, "file", flow, 1); err != nil {
		t.Fatal(err)
	}
	got := g.Reaching["file"].Uses[read]
	if g.FlowSteps != 15 || got.MayBeUnbound || !slices.Equal(got.Sites, []ir.Span{original}) {
		t.Fatalf("right branch: %+v, steps=%d", got, g.FlowSteps)
	}
	bounded := ir.NewGraph(ir.AnalysisScope{}, ir.Limits{FlowSteps: 14})
	var limit *ir.LimitError
	err := solveDefinitions(t.Context(), bounded, "file", flow, 1)
	if !errors.As(err, &limit) || limit.Resource != "FlowSteps" || len(bounded.Reaching) != 0 {
		t.Fatalf("partial result after replay budget failure: %v, %v", err, bounded.Reaching)
	}
}

// +case=Read-only branches of different lengths reach the same join with
// one snapshot. The join neither scans that snapshot nor runs twice.
func TestReadOnlyFlowJoin(t *testing.T) {
	var flow ir.ControlFlow
	x := ir.FlowVariable{Name: "x"}
	store, read := ir.Span{Start: 1, End: 2}, ir.Span{Start: 3, End: 4}
	entry := flow.Entry()
	flow.Access(entry, x, store, ir.StoreName)
	left, right := flow.Split(entry, ir.Span{}, nil, true)
	flow.Exit = flow.Join(left, flow.Next(right))
	flow.Access(flow.Exit, x, read, ir.LoadName)

	// Five blocks and two accesses for exposure and transfer, plus five edges.
	g := ir.NewGraph(ir.AnalysisScope{}, ir.Limits{FlowSteps: 19})
	if err := solveDefinitions(t.Context(), g, "file", flow, 1); err != nil {
		t.Fatal(err)
	}
	if got := g.Reaching["file"].Uses[read]; got.MayBeUnbound || !slices.Equal(got.Sites, []ir.Span{store}) {
		t.Fatal(got)
	}
}

// +case=A join that first receives the unchanged state must detach before
// adding a second path's write. The first arm still reads only the original.
func TestReachingSharedJoin(t *testing.T) {
	var flow ir.ControlFlow
	x := ir.FlowVariable{Name: "x"}
	first, second := ir.Span{Start: 1, End: 2}, ir.Span{Start: 5, End: 6}
	before, after := ir.Span{Start: 3, End: 4}, ir.Span{Start: 7, End: 8}
	entry := flow.Entry()
	flow.Access(entry, x, first, ir.StoreName)
	left, right := flow.Split(entry, ir.Span{}, nil, true)
	flow.Access(left, x, before, ir.LoadName)
	flow.Access(right, x, second, ir.StoreName)
	flow.Exit = flow.Join(left, right)
	flow.Access(flow.Exit, x, after, ir.LoadName)
	g := ir.NewGraph(ir.AnalysisScope{}, ir.Limits{})
	if err := solveDefinitions(t.Context(), g, "file", flow, 3); err != nil {
		t.Fatal(err)
	}
	uses := g.Reaching["file"].Uses
	if !slices.Equal(uses[before].Sites, []ir.Span{first}) || !slices.Equal(uses[after].Sites, []ir.Span{first, second}) {
		t.Fatal(uses)
	}
}

// +case=A failed refinement cannot publish summaries. Rebuild from the same
// structured input on retry, then serve later requests from the solved facts.
// +link=component://docs/resource.md#控制流图的生命周期
func TestDefinitionLifetime(t *testing.T) {
	site, result := ir.Span{Start: 1, End: 2}, ir.Span{Start: 3, End: 4}
	f := ir.Facts{
		Declarations:   []ir.Declaration{{Kind: "function", NameSpan: site, Parent: -1}},
		StructuredFlow: ir.StructuredFlow{{}, {ResultSite: site, ResultOwner: 0, Actions: []ir.FlowAction{ir.FlowJump{Kind: ir.Return, Result: result}}}},
	}
	g := ir.NewGraph(ir.NewAnalysisScope(map[string]ir.Facts{"a": f, "b": f}), ir.Limits{})
	ref := ir.DeclarationRef("a", 0)
	if err := g.DeclareSources(t.Context()); err != nil {
		t.Fatal(err)
	}
	var visited []string
	pass := DefinitionPass{Refine: func(_ context.Context, g *ir.Graph, path string, cfg ir.ControlFlow) error {
		visited = append(visited, path)
		if len(cfg.Blocks) != 2 || len(g.Preparation.GuardFlows) != 0 {
			t.Fatal("expected only this document's blocks")
		}
		if len(visited) == 1 {
			return ir.ErrEvidenceLimit
		}
		return nil
	}}
	paths := []string{"a", "b", "a"}
	if err := pass.Run(t.Context(), g, paths, 10); !errors.Is(err, ir.ErrEvidenceLimit) || g.Nodes[ref].Summary != nil || len(g.Preparation.InlineSummaries) != 0 || len(g.Reaching) != 0 {
		t.Fatalf("failed refinement leaked results: %v", err)
	}
	if g.Files["a"].StructuredFlow == nil {
		t.Fatal("failed pass released its retry input")
	}
	charged := g.FlowSteps
	if err := pass.Run(t.Context(), g, paths, 10); err != nil {
		t.Fatal(err)
	}
	if g.Files["a"].StructuredFlow != nil || g.Files["b"].StructuredFlow != nil {
		t.Fatal("completed pass retained structured flow")
	}
	if !slices.Equal(visited, []string{"a", "a", "b"}) || len(g.Preparation.GuardFlows) != 0 || len(g.Reaching) != 2 || !slices.Equal(g.Nodes[ref].Summary.SynchronousReturns(), []ir.Span{result}) {
		t.Fatalf("unexpected lifetime: %v %+v", visited, g.Nodes[ref].Summary)
	}
	if charged == 0 || g.FlowSteps <= charged {
		t.Fatal("rebuilding lost the original flow charge")
	}
}

// +case=A later failure preserves earlier results and their charges. Retry
// lowers only the unfinished document, including after an empty solution.
// +link=component://docs/collector.md
func TestDefinitionRetryAfterCollection(t *testing.T) {
	f := ir.Facts{StructuredFlow: ir.StructuredFlow{{}}}
	g := ir.NewGraph(ir.NewAnalysisScope(map[string]ir.Facts{"a": f, "b": f}), ir.Limits{})
	var visits []string
	pass := DefinitionPass{Refine: func(_ context.Context, _ *ir.Graph, path string, _ ir.ControlFlow) error {
		visits = append(visits, path)
		if len(visits) == 2 {
			return ir.ErrEvidenceLimit
		}
		return nil
	}}
	paths := []string{"a", "b"}
	if err := pass.Run(t.Context(), g, paths, 10); !errors.Is(err, ir.ErrEvidenceLimit) {
		t.Fatal(err)
	}
	if _, ready := g.Reaching["a"]; !ready || len(g.Reaching) != 1 ||
		g.Files["a"].StructuredFlow != nil || g.Files["b"].StructuredFlow == nil {
		t.Fatal("collection did not follow document completion")
	}
	if err := pass.Run(t.Context(), g, paths, 10); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(visits, []string{"a", "b", "b"}) || len(g.Reaching) != 2 || g.Files["b"].StructuredFlow != nil {
		t.Fatalf("unexpected retry: %v", visits)
	}
}

// +case=The same document may acquire a setter effect after a new declaration
// is loaded. Only an unchanged write sequence can reuse the fixed point.
// +link=component://docs/resource.md#跨批次复用到达定义
func TestIncrementalDefinitions(t *testing.T) {
	first, call, read := ir.Span{Start: 1, End: 2}, ir.Span{Start: 3, End: 4}, ir.Span{Start: 5, End: 6}
	name := ir.FlowVariable{Name: "value"}
	f := ir.Facts{StructuredFlow: ir.StructuredFlow{{Actions: []ir.FlowAction{
		ir.FlowAccess{Span: first, Variable: name, Kind: ir.StoreName}, ir.FlowCall{Span: call}, ir.FlowAccess{Span: read, Variable: name, Kind: ir.LoadName},
	}}}}
	cache := ir.ReachingCache{}
	run := func(write bool, steps, proofs int) (*ir.Graph, error) {
		g := ir.NewGraph(ir.NewAnalysisScope(map[string]ir.Facts{"a": f}), ir.Limits{FlowSteps: steps})
		g.Preparation.Incremental.Reaching = cache
		pass := DefinitionPass{Effect: func(string, ir.Span) (ir.FlowAccess, bool, error) {
			return ir.FlowAccess{Span: call, Variable: name, Kind: ir.StoreName}, write, nil
		}}
		return g, pass.Run(t.Context(), g, []string{"a"}, proofs)
	}
	initial, err := run(false, 100, 1)
	if err != nil {
		t.Fatal(err)
	}
	sites := initial.Reaching["a"].Uses[read].Sites
	if !slices.Equal(sites, []ir.Span{first}) {
		t.Fatalf("initial %v", sites)
	}
	next, err := run(false, initial.FlowSteps, 1)
	if err != nil || next.FlowSteps != initial.FlowSteps || next.Remaining(1) != 0 || &next.Reaching["a"].Uses[read].Sites[0] != &sites[0] {
		t.Fatal("fixed point was not shared or charged", err)
	}
	if _, err := run(false, initial.FlowSteps-1, 1); err == nil {
		t.Fatal("reuse bypassed flow limit")
	}
	if _, err := run(false, 100, 0); !errors.Is(err, ir.ErrEvidenceLimit) {
		t.Fatal("reuse bypassed evidence limit", err)
	}
	changed, err := run(true, 100, 1)
	if err != nil || !slices.Equal(changed.Reaching["a"].Uses[read].Sites, []ir.Span{call}) {
		t.Fatal("stale result after setter appeared", err)
	}
	restored, err := run(false, 100, 1)
	if err != nil || !slices.Equal(restored.Reaching["a"].Uses[read].Sites, []ir.Span{first}) {
		t.Fatal("stale result after setter disappeared", err)
	}
}
