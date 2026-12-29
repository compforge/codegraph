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
	scope := ir.NewAnalysisScope(map[string]ir.Facts{"src": f})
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

// +case=Only a completed refinement can be reused. Rebuilding a released
// document charges the same flow budget again.
// +link=component://docs/resource.md#计算与释放契约
func TestDocumentFlowLifetime(t *testing.T) {
	facts := ir.Facts{StructuredFlow: ir.StructuredFlow{{Actions: []ir.FlowAction{
		ir.FlowAccess{Kind: ir.LoadName},
	}}}}
	g := ir.NewGraph(ir.NewAnalysisScope(map[string]ir.Facts{"src": facts}), ir.Limits{})
	f := documentFlow{graph: g, path: "src"}
	attempts := 0
	failure := errors.New("refinement failed")
	f.pass.Refine = func(context.Context, *ir.Graph, string, []ir.BasicBlock) error {
		attempts++
		if attempts == 1 {
			return failure
		}
		return nil
	}
	if err := f.Analyze(t.Context()); !errors.Is(err, failure) || f.ready || f.cfg.Blocks != nil {
		t.Fatal("partial refinement", err)
	}
	if err := f.Analyze(t.Context()); err != nil || !f.ready || len(f.cfg.Blocks) == 0 {
		t.Fatal("retry", err)
	}
	steps := g.FlowSteps
	if err := f.Analyze(t.Context()); err != nil || attempts != 2 || g.FlowSteps != steps {
		t.Fatal("repeated refinement", err, attempts, g.FlowSteps)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := f.Analyze(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	f.Release()
	f.Release()
	if f.ready || f.cfg.Blocks != nil || f.summaries != nil {
		t.Fatal("released document kept flow data")
	}
	if err := f.Analyze(t.Context()); err != nil || attempts != 3 || g.FlowSteps <= steps {
		t.Fatal("rebuild", err, attempts, g.FlowSteps)
	}
}
