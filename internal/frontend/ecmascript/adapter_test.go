package ecmascript

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=Early receiver queries and the regular call passes share one
// analysis per file, including empty bodies and exact work limits.
// +link=component://docs/compiler/pipeline.md#编译顺序
func TestEarlyReceiverFlow(t *testing.T) {
	name := ir.FlowVariable{Name: "run"}
	store := ir.FlowAccess{Variable: name, Kind: ir.StoreName, Span: ir.Span{Start: 1, End: 4}}
	read := ir.FlowAccess{Variable: name, Kind: ir.LoadName, Span: ir.Span{Start: 5, End: 8}}
	facts := func(path string) ir.Facts {
		return ir.Facts{Path: path, Language: "typescript", Calls: []ir.Call{{Name: "run"}},
			StructuredFlow: ir.StructuredFlow{{Actions: []ir.FlowAction{store, read}}}}
	}
	scope := ir.NewAnalysisScope(map[string]ir.Facts{
		"a.ts": facts("a.ts"), "b.ts": facts("b.ts"),
		"empty.ts": {Path: "empty.ts", StructuredFlow: ir.StructuredFlow{{}}},
		"none.ts":  {Path: "none.ts"},
	})
	paths := []string{"a.ts", "b.ts", "empty.ts", "none.ts"}
	complete := func(g *ir.Graph) error {
		for _, pass := range Pipeline().PrepareCalls {
			if err := pass.Run(t.Context(), g, paths, 2); err != nil {
				return err
			}
		}
		return nil
	}
	for _, demand := range []bool{false, true} {
		full := ir.NewGraph(scope, ir.Limits{})
		full.Plan.DemandDriven = demand
		if err := complete(full); err != nil {
			t.Fatal(err)
		}
		if len(full.Preparation.GuardFlows) != 0 || len(full.Reaching) != 3 || full.Remaining(2) != 0 {
			t.Fatalf("demand=%v baseline definitions %+v", demand, full.Reaching)
		}
		g := ir.NewGraph(scope, ir.Limits{FlowSteps: full.FlowSteps})
		g.Plan.DemandDriven = demand
		early := []string{"a.ts", "empty.ts", "a.ts", "none.ts"}
		if err := ensureReaching(t.Context(), g, early, 2); err != nil {
			t.Fatal(err)
		}
		if g.Files["a.ts"].StructuredFlow != nil || g.Files["empty.ts"].StructuredFlow != nil ||
			g.Files["b.ts"].StructuredFlow == nil || scope.Files["a.ts"].StructuredFlow == nil {
			t.Fatal("collection must detach only completed documents in this solve")
		}
		if len(g.Preparation.GuardFlows) != 0 || len(g.Reaching) != 2 || g.Remaining(2) != 1 {
			t.Fatalf("unexpected partial work %+v", g.Reaching)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := ensureReaching(ctx, g, early, 2); !errors.Is(err, context.Canceled) {
			t.Fatalf("cached paths masked cancellation: %v", err)
		}
		if err := complete(g); err != nil {
			t.Fatal(err)
		}
		for _, path := range paths {
			if g.Files[path].StructuredFlow != nil || g.Scope.Files[path].StructuredFlow != nil {
				t.Fatalf("%s: final pass retained structured flow", path)
			}
		}
		if len(g.Preparation.GuardFlows) != 0 || g.FlowSteps != full.FlowSteps || g.Remaining(2) != 0 || !reflect.DeepEqual(g.Reaching, full.Reaching) {
			t.Fatalf("demand=%v steps %d want %d definitions %+v", demand, g.FlowSteps, full.FlowSteps, g.Reaching)
		}
		limited := ir.NewGraph(scope, ir.Limits{FlowSteps: full.FlowSteps - 1})
		limited.Plan.DemandDriven = demand
		var budget *ir.LimitError
		if err := ensureReaching(t.Context(), limited, paths, 2); !errors.As(err, &budget) || budget.Resource != "FlowSteps" {
			t.Fatalf("missing flow limit: %v", err)
		}
	}
}
