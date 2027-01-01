package flow

import (
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// Include capture selection and predecessor preparation in every iteration.
// Restore the access slices when refinement removed an unstable read.
func BenchmarkCaptureFlow(b *testing.B) {
	for _, tc := range []struct {
		name            string
		reads, branches int
		write           bool
	}{
		{"single", 1, 16, false},
		{"pair", 2, 16, false},
		{"repeated", 16, 16, false},
		{"lateWrite", 16, 16, true},
		{"earlyWrite", 16, 0, true},
		{"straight", 16, 0, false},
	} {
		b.Run(tc.name, func(b *testing.B) {
			var cfg ir.ControlFlow
			at := cfg.Entry()
			x := ir.FlowVariable{Name: "item"}
			cfg.Access(at, x, ir.Span{}, ir.StoreName)
			captures := map[ir.Span]bool{}
			for i := range tc.reads {
				site := ir.Span{Start: i + 1, End: i + 2}
				cfg.Access(at, x, site, ir.LoadName)
				captures[site] = true
			}
			for range tc.branches {
				yes, no := cfg.Split(at, ir.Span{}, nil, true)
				at = cfg.Join(yes, no)
			}
			want := tc.reads + 1
			if tc.write {
				cfg.Access(at, x, ir.Span{}, ir.StoreName)
				want = 1
				if at == 0 {
					want++
				}
			}
			initial := append([]ir.FlowAccess(nil), cfg.Blocks[0].Accesses...)
			g := ir.NewGraph(ir.AnalysisScope{}, ir.Limits{})
			b.ReportAllocs()
			for b.Loop() {
				cfg.Blocks[0].Accesses = append(cfg.Blocks[0].Accesses[:0], initial...)
				g.FlowSteps = 0
				if err := RefineCaptures(b.Context(), g, cfg, captures); err != nil || len(cfg.Blocks[0].Accesses) != want {
					b.Fatalf("got %d accesses, want %d, err=%v", len(cfg.Blocks[0].Accesses), want, err)
				}
			}
			b.ReportMetric(float64(g.FlowSteps), "steps/op")
		})
	}
}
