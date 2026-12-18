package flow

import (
	"errors"
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=The handler sees the entry and both writes. Its return must
// pass through cleanup without contributing to the normal file exit.
// +link=component://docs/analysis.md#异常控制流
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
	g := ir.NewGraph(ir.NewBuildScope(map[string]ir.Facts{"src": facts}, ""), ir.Limits{})
	paths := []string{"src"}
	if err := Lower(t.Context(), g, paths, 100); err != nil {
		t.Fatal(err)
	}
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
	scope := ir.NewBuildScope(map[string]ir.Facts{"src": facts}, "")
	paths := []string{"src"}
	g := ir.NewGraph(scope, ir.Limits{FlowSteps: 25})
	var limit *ir.LimitError
	if err := Lower(t.Context(), g, paths, 100); !errors.As(err, &limit) || limit.Resource != "FlowSteps" || len(g.Flow) != 0 {
		t.Fatal(err, g.Flow)
	}
	g = ir.NewGraph(scope, ir.Limits{FlowSteps: 500})
	if err := Lower(t.Context(), g, paths, 100); err != nil {
		t.Fatal(err)
	}
	if got := g.Flow["src"].Functions[owner].Returns; !slices.Equal(got, []ir.Span{result}) {
		t.Fatal(got)
	}
}
