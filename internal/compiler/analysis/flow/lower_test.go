package flow

import (
	"context"
	"errors"
	"testing"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

// +case=A failed branch expansion cannot publish a partial CFG.
// +link=component://docs/compiler/analysis.md#结构化控制流
func TestLoweringLimits(t *testing.T) {
	selector := &ir.FlowBranch{Condition: &ir.BranchCondition{Actions: []ir.FlowAction{ir.FlowAccess{Kind: ir.LoadName}}}}
	f := ir.Facts{StructuredFlow: ir.StructuredFlow{{Actions: []ir.FlowAction{selector}}}}
	scope := ir.NewBuildScope(map[string]ir.Facts{"src": f})
	paths := []string{"src"}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	g := ir.NewGraph(scope, ir.Limits{FlowSteps: 1})
	if err := Lower(ctx, g, paths, 100); !errors.Is(err, context.Canceled) || len(g.Flow) != 0 {
		t.Fatal(err, g.Flow)
	}
	var limit *ir.LimitError
	if err := Lower(t.Context(), g, paths, 100); !errors.As(err, &limit) || limit.Resource != "FlowSteps" || len(g.Flow) != 0 {
		t.Fatal(err, g.Flow)
	}
	g = ir.NewGraph(scope, ir.Limits{})
	if err := Lower(t.Context(), g, paths, 100); err != nil || len(g.Flow["src"].Blocks[0].Successors) != 2 {
		t.Fatal(err, g.Flow)
	}
}
