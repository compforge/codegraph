package flow

import (
	"errors"
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

// +case=The duplicate arm receives only fallthrough. A middle default
// sees writes in a later computed label, as does an unmatched exit.
// +link=component://docs/compiler/analysis.md#结构化控制流
func TestSwitchDefinitions(t *testing.T) {
	access := func(kind ir.AccessKind, i int) ir.FlowAccess {
		return ir.FlowAccess{Variable: ir.FlowVariable{Name: "f"}, Kind: kind, Span: ir.Span{Start: i, End: i + 1}}
	}
	first, late := access(ir.StoreName, 1), access(ir.StoreName, 4)
	duplicate, fallback, after := access(ir.LoadName, 2), access(ir.LoadName, 3), access(ir.LoadName, 5)
	stop := ir.FlowJump{Kind: ir.Break}
	sw := &ir.FlowSwitch{Clauses: []ir.FlowClause{
		{Condition: &ir.BranchCondition{}, Body: []ir.FlowAction{first}},
		{Condition: &ir.BranchCondition{}, Duplicate: true, Body: []ir.FlowAction{duplicate, stop}},
		{Body: []ir.FlowAction{fallback, stop}},
		{Condition: &ir.BranchCondition{Actions: []ir.FlowAction{late}}},
	}}
	check := func(actions []ir.FlowAction, want map[ir.Span][]ir.Span) {
		t.Helper()
		f := ir.Facts{StructuredFlow: ir.StructuredFlow{{Actions: actions}}}
		scope := ir.NewBuildScope(map[string]ir.Facts{"src": f})
		paths := []string{"src"}
		g := ir.NewGraph(scope, ir.Limits{FlowSteps: len(actions)})
		var limit *ir.LimitError
		if err := Lower(t.Context(), g, paths, 100); !errors.As(err, &limit) || limit.Resource != "FlowSteps" || len(g.Flow) != 0 {
			t.Fatal(err, g.Flow)
		}
		g = ir.NewGraph(scope, ir.Limits{})
		if err := Lower(t.Context(), g, paths, 100); err != nil {
			t.Fatal(err)
		}
		if err := FindReachingDefinitions(t.Context(), g, paths, 100); err != nil {
			t.Fatal(err)
		}
		for site, sites := range want {
			if got := g.Index.Reaching["src"].Uses[site]; got.MayBeUnbound || !slices.Equal(got.Sites, sites) {
				t.Errorf("read %v got %v want %v", site, got, sites)
			}
		}
	}
	check([]ir.FlowAction{sw, &ir.FlowSwitch{}, after}, map[ir.Span][]ir.Span{
		duplicate.Span: {first.Span}, fallback.Span: {late.Span}, after.Span: {first.Span, late.Span},
	})
	check([]ir.FlowAction{first, &ir.FlowSwitch{Clauses: []ir.FlowClause{
		{Condition: &ir.BranchCondition{}, Body: []ir.FlowAction{late}},
	}}, after}, map[ir.Span][]ir.Span{after.Span: {first.Span, late.Span}})

	// Continue resumes the enclosing loop after cleanup. Break stays local.
	update := access(ir.LoadName, 6)
	region := &ir.FlowTry{Body: []ir.FlowAction{ir.FlowJump{Kind: ir.Continue}}, Finally: []ir.FlowAction{first}}
	choice := &ir.FlowSwitch{Clauses: []ir.FlowClause{
		{Condition: &ir.BranchCondition{}, Body: []ir.FlowAction{region}},
		{Body: []ir.FlowAction{late, stop}},
	}}
	loop := &ir.FlowLoop{PostTest: true, Mode: ir.NeverLoop, Body: []ir.FlowAction{choice, after}, Update: []ir.FlowAction{update}}
	check([]ir.FlowAction{loop}, map[ir.Span][]ir.Span{
		after.Span: {late.Span}, update.Span: {first.Span, late.Span},
	})
}
