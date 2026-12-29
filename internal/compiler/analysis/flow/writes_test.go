package flow

import (
	"context"
	"errors"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=A store before the read matters only if a path returns to its block.
// +link=component://docs/compiler/analysis.md#闭包捕获
func TestMayWriteAfter(t *testing.T) {
	x := ir.FlowVariable{Name: "x"}
	store := ir.FlowAccess{Variable: x, Kind: ir.StoreName}
	read := ir.FlowAccess{Variable: x, Kind: ir.LoadName}
	shadow := ir.FlowAccess{Variable: ir.FlowVariable{Name: "x", Scope: 1}, Kind: ir.StoreName}
	for _, tc := range []struct {
		name string
		next ir.BasicBlock
		want bool
	}{
		{"shadow", ir.BasicBlock{Accesses: []ir.FlowAccess{shadow}}, false},
		{"back edge", ir.BasicBlock{Successors: []ir.FlowEdge{{To: 0}}}, true},
		{"loop without write", ir.BasicBlock{Successors: []ir.FlowEdge{{To: 1}}}, false},
		{"delete", ir.BasicBlock{Accesses: []ir.FlowAccess{{Variable: x, Kind: ir.DeleteName}}}, true},
		{"barrier", ir.BasicBlock{Barrier: ir.InvalidateAll}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := ir.NewGraph(ir.AnalysisScope{}, ir.Limits{})
			blocks := []ir.BasicBlock{
				{Accesses: []ir.FlowAccess{store, read}, Successors: []ir.FlowEdge{{To: 1}, {To: 2}}},
				tc.next, {},
			}
			if got, err := MayWriteAfter(t.Context(), g, blocks, 0, 1); err != nil || got != tc.want {
				t.Fatalf("MayWriteAfter = %v, %v, want %v", got, err, tc.want)
			}
		})
	}
	g := ir.NewGraph(ir.AnalysisScope{}, ir.Limits{FlowSteps: 1})
	blocks := []ir.BasicBlock{{Accesses: []ir.FlowAccess{read, store}}}
	var limit *ir.LimitError
	if _, err := MayWriteAfter(t.Context(), g, blocks, 0, 0); !errors.As(err, &limit) || limit.Resource != "FlowSteps" {
		t.Fatalf("expected flow limit, got %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := MayWriteAfter(ctx, g, blocks, 0, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}
