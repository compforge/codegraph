package flow

import (
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// Measure planning and propagation together. Each loop can change a definition
// consumed by the following branches. The straight path has the same joins.
func BenchmarkForwardFlow(b *testing.B) {
	for _, tc := range []struct {
		name            string
		loops, branches int
	}{
		{"branches", 0, 16},
		{"loop", 1, 0},
		{"loopThenBranches", 1, 16},
		{"successiveLoops", 8, 0},
	} {
		b.Run(tc.name, func(b *testing.B) {
			var cfg ir.ControlFlow
			at := cfg.Entry()
			write := func(block, variable int) {
				cfg.Access(block, ir.FlowVariable{Name: "v", Scope: variable}, ir.Span{Start: block, End: block + 1}, ir.StoreName)
			}
			for i := range tc.loops {
				head := cfg.Next(at)
				body, exit := cfg.Split(head, ir.Span{}, nil, true)
				write(body, i)
				cfg.Connect(body, head)
				at = exit
			}
			for i := range tc.branches {
				yes, no := cfg.Split(at, ir.Span{}, nil, true)
				write(yes, i+tc.loops)
				at = cfg.Join(yes, no)
			}
			cfg.Exit = at
			g := ir.NewGraph(ir.AnalysisScope{}, ir.Limits{})
			analysis := forwardAnalysis[definitionState]{
				transfer: func(s definitionState, block ir.BasicBlock) { s.apply(block, nil, nil) },
				join:     definitionState.join,
			}
			b.ReportAllocs()
			for b.Loop() {
				g.FlowSteps = 0
				inputs, err := solveForward(b.Context(), g, cfg, analysis)
				if err != nil || len(inputs[cfg.Exit]) != tc.loops+tc.branches {
					b.Fatal("unexpected exit", err)
				}
			}
			b.ReportMetric(float64(g.FlowSteps), "steps/op")
		})
	}
}
