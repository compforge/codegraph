package flow

import (
	"context"
	"errors"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=A failed branch expansion cannot publish a partial CFG.
// +link=component://docs/compiler/analysis.md#结构化控制流
func TestLoweringLimits(t *testing.T) {
	selector := &ir.FlowBranch{Condition: &ir.BranchCondition{Actions: []ir.FlowAction{ir.FlowAccess{Kind: ir.LoadName}}}}
	f := ir.Facts{StructuredFlow: ir.StructuredFlow{{Actions: []ir.FlowAction{selector}}}}
	scope := ir.NewBuildScope(map[string]ir.Facts{"src": f})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	g := ir.NewGraph(scope, ir.Limits{FlowSteps: 1})
	if cfg, _, err := lower(ctx, g, "src", nil); !errors.Is(err, context.Canceled) || len(cfg.Blocks) != 0 {
		t.Fatal(err, cfg)
	}
	var limit *ir.LimitError
	if cfg, _, err := lower(t.Context(), g, "src", nil); !errors.As(err, &limit) || limit.Resource != "FlowSteps" || len(cfg.Blocks) != 0 {
		t.Fatal(err, cfg)
	}
	g = ir.NewGraph(scope, ir.Limits{})
	if cfg, _, err := lower(t.Context(), g, "src", nil); err != nil || len(cfg.Blocks[0].Successors) != 2 {
		t.Fatal(err, cfg)
	}
}
