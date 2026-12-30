package flow

import (
	"errors"
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=The handler sees the entry and both writes. Its return must
// pass through cleanup without contributing to the normal file exit.
// +link=component://docs/compiler/analysis.md#异常控制流
func TestExceptionReachingDefinitions(t *testing.T) {
	name := ir.FlowVariable{Name: "f"}
	access := func(kind ir.AccessKind, i int) ir.FlowAccess {
		return ir.FlowAccess{Variable: name, Kind: kind, Span: ir.Span{Start: i, End: i + 1}}
	}
	a, b, c, d := access(ir.StoreName, 1), access(ir.StoreName, 2), access(ir.StoreName, 3), access(ir.StoreName, 5)
	handler, cleanup, after := access(ir.LoadName, 4), access(ir.LoadName, 6), access(ir.LoadName, 7)
	region := &ir.FlowTry{
		Body:     []ir.FlowAction{b, c},
		Handlers: []ir.FlowHandler{{CatchAll: true, Body: []ir.FlowAction{handler, d, ir.FlowJump{Kind: ir.Return}}}},
		Finally:  []ir.FlowAction{cleanup},
	}
	facts := ir.Facts{StructuredFlow: ir.StructuredFlow{{Actions: []ir.FlowAction{a, region, after}}}}
	g := ir.NewGraph(ir.NewAnalysisScope(map[string]ir.Facts{"src": facts}), ir.Limits{})
	paths := []string{"src"}
	if err := FindReachingDefinitions(t.Context(), g, paths, 100); err != nil {
		t.Fatal(err)
	}
	defs := g.Index.Reaching["src"]
	for site, want := range map[ir.Span][]ir.Span{
		handler.Span: {a.Span, b.Span, c.Span},
		cleanup.Span: {a.Span, b.Span, c.Span, d.Span},
		after.Span:   {c.Span},
	} {
		if got := defs.Uses[site]; got.MayBeUnbound || !slices.Equal(got.Sites, want) {
			t.Errorf("read %v got %v want %v", site, got, want)
		}
	}
}

// +case=An abrupt completion can execute the cleanup read without
// reaching a use after the try. Both projections consume evidence.
// +link=component://docs/compiler/analysis.md#异常控制流
func TestNormalCleanupSnapshot(t *testing.T) {
	root := ir.Span{Start: 1, End: 2}
	slot := ir.FlowVariable{Name: "cb", Receiver: root}
	first := ir.FlowAccess{Variable: slot, Span: root, Kind: ir.StoreName}
	second := ir.FlowAccess{Variable: slot, Span: ir.Span{Start: 3, End: 4}, Kind: ir.StoreName}
	all := ir.FlowAccess{Variable: slot, Span: ir.Span{Start: 5, End: 6}, Kind: ir.LoadName, Snapshot: true}
	normal := all
	normal.NormalOnly = true
	for _, jump := range []ir.FlowAction{nil, ir.FlowJump{Kind: ir.Throw}, ir.FlowJump{Kind: ir.Return}, ir.FlowJump{Kind: ir.Break}, ir.FlowJump{Kind: ir.Continue}} {
		region := &ir.FlowTry{Body: []ir.FlowAction{second}, Finally: []ir.FlowAction{all, normal}}
		var action ir.FlowAction = region
		if jump != nil {
			region.Body = append(region.Body, jump)
			if k := jump.(ir.FlowJump).Kind; k == ir.Break || k == ir.Continue {
				action = &ir.FlowLoop{Condition: &ir.BranchCondition{}, Body: []ir.FlowAction{region}}
			}
		}
		f := ir.Facts{StructuredFlow: ir.StructuredFlow{{Actions: []ir.FlowAction{first, action}}}}
		scope := ir.NewAnalysisScope(map[string]ir.Facts{"src": f})
		g := ir.NewGraph(scope, ir.Limits{})
		paths := []string{"src"}
		want := 2
		if jump == nil {
			want++
		}
		if err := FindReachingDefinitions(t.Context(), g, paths, want-1); !errors.Is(err, ir.ErrEvidenceLimit) || len(g.Index.Reaching) > 0 {
			t.Fatal(jump, err)
		}
		if err := FindReachingDefinitions(t.Context(), g, paths, want); err != nil {
			t.Fatal(jump, err)
		}
		snapshots := g.Index.Reaching["src"].Snapshots
		got, ok := snapshots[normal]
		if !slices.Equal(snapshots[all].Sites, []ir.Span{first.Span, second.Span}) || ok != (jump == nil) || ok && (got.MayBeUnbound || !slices.Equal(got.Sites, []ir.Span{second.Span})) {
			t.Fatalf("jump=%+v snapshots=%+v", jump, snapshots)
		}
	}
}

// +case=One source read in finally observes two different object slots
// and the lexical binding. Only the conditionally written slot can be absent.
// +link=component://docs/compiler/analysis.md#到达定义
func TestSharedReadSnapshots(t *testing.T) {
	site := ir.Span{Start: 10, End: 11}
	root := ir.Span{Start: 1, End: 2}
	obj := ir.FlowAccess{Kind: ir.LoadName, Variable: ir.FlowVariable{Name: "x"}, Span: site}
	a := ir.FlowAccess{Kind: ir.LoadName, Variable: ir.FlowVariable{Name: "a", Receiver: root}, Span: site, Snapshot: true}
	b := ir.FlowAccess{Kind: ir.LoadName, Variable: ir.FlowVariable{Name: "b", Receiver: root}, Span: site, Snapshot: true}
	store := func(read ir.FlowAccess, span ir.Span) ir.FlowAccess {
		return ir.FlowAccess{Kind: ir.StoreName, Variable: read.Variable, Span: span}
	}
	first := store(a, ir.Span{Start: 3, End: 4})
	second := store(b, ir.Span{Start: 5, End: 6})
	branch := &ir.FlowBranch{Condition: &ir.BranchCondition{}, Yes: []ir.FlowAction{second, ir.FlowJump{Kind: ir.Return}}}
	region := &ir.FlowTry{Body: []ir.FlowAction{branch}, Finally: []ir.FlowAction{obj, a, b}}
	f := ir.Facts{StructuredFlow: ir.StructuredFlow{{Actions: []ir.FlowAction{store(obj, root), first, region}}}}
	f.Calls = []ir.Call{{Name: "x"}}
	scope := ir.NewAnalysisScope(map[string]ir.Facts{"src": f})
	for _, demand := range []bool{false, true} {
		g := ir.NewGraph(scope, ir.Limits{})
		g.Plan.DemandDriven = demand
		paths := []string{"src"}
		if err := FindReachingDefinitions(t.Context(), g, paths, 2); !errors.Is(err, ir.ErrEvidenceLimit) || len(g.Index.Reaching) != 0 {
			t.Fatalf("partial snapshot with low budget: %v %+v", err, g.Index.Reaching)
		}
		if err := FindReachingDefinitions(t.Context(), g, paths, 3); err != nil {
			t.Fatal(err)
		}
		got := g.Index.Reaching["src"]
		if len(got.Uses) != 1 || !slices.Equal(got.Uses[site].Sites, []ir.Span{root}) ||
			len(got.Snapshots) != 2 || got.Snapshots[a].MayBeUnbound || !slices.Equal(got.Snapshots[a].Sites, []ir.Span{first.Span}) ||
			!got.Snapshots[b].MayBeUnbound || !slices.Equal(got.Snapshots[b].Sites, []ir.Span{second.Span}) || g.Remaining(3) != 0 {
			t.Fatalf("demand=%v definitions %+v", demand, got)
		}
	}
}

// +case=The same detached call can gain or lose a write as project
// bindings change. Exceptional control can see both sides of that write.
// +link=component://docs/compiler/analysis.md#属性中的函数值
func TestCallEffectReaching(t *testing.T) {
	slot := ir.FlowVariable{Name: "row", Receiver: ir.Span{Start: 1, End: 2}}
	initial := ir.FlowAccess{Kind: ir.StoreName, Variable: slot, Span: ir.Span{Start: 3, End: 4}}
	call := ir.FlowCall{Span: ir.Span{Start: 5, End: 10}}
	handler := ir.FlowAccess{Kind: ir.LoadName, Variable: slot, Span: ir.Span{Start: 11, End: 12}}
	after := ir.FlowAccess{Kind: ir.LoadName, Variable: slot, Span: ir.Span{Start: 13, End: 14}}
	region := &ir.FlowTry{Body: []ir.FlowAction{call}, Handlers: []ir.FlowHandler{{CatchAll: true, Body: []ir.FlowAction{handler, ir.FlowJump{Kind: ir.Return}}}}}
	f := ir.Facts{StructuredFlow: ir.StructuredFlow{{Actions: []ir.FlowAction{initial, region, after}}}}
	scope := ir.NewAnalysisScope(map[string]ir.Facts{"src": f})
	paths := []string{"src"}
	calls := 0
	write := func(path string, site ir.Span) (ir.FlowAccess, bool, error) {
		if path != "src" || site != call.Span {
			t.Fatalf("unexpected site %s %v", path, site)
		}
		calls++
		return ir.FlowAccess{Kind: ir.StoreName, Variable: slot, Span: site}, true, nil
	}
	g := ir.NewGraph(scope, ir.Limits{})
	fail := func(string, ir.Span) (ir.FlowAccess, bool, error) { return ir.FlowAccess{}, false, ir.ErrEvidenceLimit }
	if err := (DefinitionPass{Effect: fail}).Run(t.Context(), g, paths, 100); !errors.Is(err, ir.ErrEvidenceLimit) || len(g.Preparation.GuardFlows) != 0 {
		t.Fatal(err, g.Preparation.GuardFlows)
	}
	for _, effect := range []CallEffect{write, nil} {
		g = ir.NewGraph(scope, ir.Limits{})
		if err := (DefinitionPass{Effect: effect}).Run(t.Context(), g, paths, 100); err != nil {
			t.Fatal(err)
		}
		if err := (DefinitionPass{Effect: fail}).Run(t.Context(), g, paths, 100); err != nil {
			t.Fatal(err)
		}
		catchSites, normalSite := []ir.Span{initial.Span}, initial.Span
		if effect != nil {
			catchSites = append(catchSites, call.Span)
			normalSite = call.Span
		}
		uses := g.Index.Reaching["src"].Uses
		if calls != 1 || uses[handler.Span].MayBeUnbound || uses[after.Span].MayBeUnbound ||
			!slices.Equal(uses[handler.Span].Sites, catchSites) || !slices.Equal(uses[after.Span].Sites, []ir.Span{normalSite}) {
			t.Fatalf("calls=%d uses=%v", calls, uses)
		}
	}
}

// +case=Nested cleanup shares exceptional continuations even when the
// same region also has a normal exit. Retrying after a budget failure
// reuses only the detached syntax facts.
func TestNestedCleanupBudget(t *testing.T) {
	result := ir.Span{Start: 1, End: 2}
	actions := []ir.FlowAction{ir.FlowJump{Kind: ir.Return, Result: result}}
	for range 20 {
		actions = []ir.FlowAction{&ir.FlowTry{Finally: actions}}
	}
	owner := ir.Span{Start: 3, End: 4}
	facts := ir.Facts{StructuredFlow: ir.StructuredFlow{{}, {Actions: actions, ResultSite: owner}}}
	scope := ir.NewAnalysisScope(map[string]ir.Facts{"src": facts})

	g := ir.NewGraph(scope, ir.Limits{FlowSteps: 25})
	var limit *ir.LimitError
	if _, summaries, err := lower(t.Context(), g, "src", nil); !errors.As(err, &limit) || limit.Resource != "FlowSteps" || len(summaries) != 0 {
		t.Fatal(err, summaries)
	}
	g = ir.NewGraph(scope, ir.Limits{FlowSteps: 500})
	_, summaries, err := lower(t.Context(), g, "src", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := summaries[1].Returns; !slices.Equal(got, []ir.Span{result}) {
		t.Fatal(got)
	}
}

// +case=An opaque jump leaves coverage unknown. It does not suppress the
// no-value summary of an independent body in the same document.
// +link=component://docs/compiler/analysis.md#函数摘要
func TestOpaqueReturnCoverage(t *testing.T) {
	f := ir.Facts{StructuredFlow: ir.StructuredFlow{
		{},
		{ResultSite: ir.Span{End: 1}, Actions: []ir.FlowAction{ir.FlowInvalidation{MayJump: true}}},
		{ResultSite: ir.Span{Start: 2, End: 3}},
	}}
	g := ir.NewGraph(ir.NewAnalysisScope(map[string]ir.Facts{"src": f}), ir.Limits{})
	_, summaries, err := lower(t.Context(), g, "src", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(summaries) != 3 || summaries[1].Coverage() != ir.UnknownReturns || summaries[2].Coverage() != ir.NoValueReturns {
		t.Fatalf("unexpected exit coverage: %+v", summaries)
	}
}
