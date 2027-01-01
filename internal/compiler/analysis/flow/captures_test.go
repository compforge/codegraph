package flow

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=Compare shared capture checks with independent forward searches on
// every three-block directed graph, including self-loops and disconnected blocks.
// +link=component://docs/compiler/analysis.md#闭包捕获
func TestCaptureReachability(t *testing.T) {
	x := ir.FlowVariable{Name: "x"}
	shadow := ir.FlowVariable{Name: "x", Scope: 1}
	field := ir.FlowVariable{Name: "x", Receiver: ir.Span{Start: 10, End: 12}}
	for mask := 0; mask < 1<<9; mask++ {
		var cfg ir.ControlFlow
		// Independent entries may reuse all variable identities.
		cfg.Access(cfg.Entry(), x, ir.Span{}, ir.StoreName)
		entry := cfg.Entry()
		cfg.Blocks = append(cfg.Blocks, ir.BasicBlock{}, ir.BasicBlock{})
		captures := map[ir.Span]bool{}
		read := func(at int, v ir.FlowVariable) {
			site := ir.Span{Start: len(captures) + 1, End: len(captures) + 2}
			captures[site] = true
			cfg.Access(at, v, site, ir.LoadName)
		}
		for i := range 3 {
			at := entry + i
			for j := range 3 {
				if mask&(1<<(3*i+j)) != 0 {
					cfg.Connect(at, entry+j)
				}
			}
			read(at, x)
			read(at, field)
			cfg.Access(at, x, ir.Span{}, ir.LoadName) // Ordinary load.
			if i == 0 {
				cfg.Access(at, x, ir.Span{}, ir.StoreName)
			}
			if i == 1 {
				cfg.Access(at, shadow, ir.Span{}, ir.DeleteName)
			}
			if i == 2 && mask%2 == 0 {
				cfg.Blocks[at].Barrier = ir.InvalidateWrites
			}
			read(at, shadow)
			read(at, x)
			read(at, field)
		}
		cfg.Access(cfg.Entry(), field, ir.Span{}, ir.DeleteName)
		want := make([][]ir.FlowAccess, len(cfg.Blocks))
		g := ir.NewGraph(ir.AnalysisScope{}, ir.Limits{})
		for i, b := range cfg.Blocks {
			for j, a := range b.Accesses {
				if captures[a.Span] {
					changed, err := MayWriteAfter(t.Context(), g, cfg.Blocks, i, j)
					if err != nil {
						t.Fatal(err)
					}
					if changed {
						continue
					}
				}
				want[i] = append(want[i], a)
			}
		}
		if err := RefineCaptures(t.Context(), g, cfg, captures); err != nil {
			t.Fatal(err)
		}
		for i, b := range cfg.Blocks {
			if !slices.Equal(b.Accesses, want[i]) {
				t.Fatalf("edges %09b block %d: got %v want %v", mask, i, b.Accesses, want[i])
			}
		}
	}
}

// +case=More reads of one variable add local access costs without another
// graph traversal. Cancellation and flow limits still stop refinement.
func TestCaptureBudget(t *testing.T) {
	var cfg ir.ControlFlow
	at := cfg.Entry()
	x := ir.FlowVariable{Name: "x"}
	site := ir.Span{Start: 1, End: 2}
	captures := map[ir.Span]bool{site: true}
	for range 2 {
		cfg.Access(at, x, site, ir.LoadName)
	}
	cfg.Access(cfg.Next(at), x, ir.Span{}, ir.StoreName)
	g := ir.NewGraph(ir.AnalysisScope{}, ir.Limits{FlowSteps: 6})
	var limit *ir.LimitError
	if err := RefineCaptures(t.Context(), g, cfg, captures); !errors.As(err, &limit) || limit.Resource != "FlowSteps" {
		t.Fatalf("got %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := RefineCaptures(ctx, g, cfg, captures); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	g = ir.NewGraph(ir.AnalysisScope{}, ir.Limits{})
	if err := RefineCaptures(t.Context(), g, cfg, captures); err != nil || len(cfg.Blocks[at].Accesses) != 0 {
		t.Fatal(err, cfg.Blocks)
	}
	pair := g.FlowSteps
	const extra = 8
	for range 2 + extra {
		cfg.Access(at, x, site, ir.LoadName)
	}
	g.FlowSteps = 0
	if err := RefineCaptures(t.Context(), g, cfg, captures); err != nil || g.FlowSteps != pair+2*extra {
		t.Fatal(err, g.FlowSteps, pair)
	}
}
