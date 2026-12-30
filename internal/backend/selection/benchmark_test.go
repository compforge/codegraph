package selection

import (
	"testing"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// Measure the whole selection, including the cost of preparing and discarding
// adjacency. The semantic tables are shared across policies and iterations.
func BenchmarkBridgeSelection(b *testing.B) {
	const count = 4096
	for _, tc := range []struct {
		name   string
		stride int
		fanout int
	}{
		{"anchors", 1, 2},
		{"chains", 4, 1},
		{"fanout", 4, 8},
		{"filtered", 4, 8},
	} {
		b.Run(tc.name, func(b *testing.B) {
			index := ir.NewIndex(nil)
			ref := func(i int) ir.Ref { return ir.DeclarationRef("example.go", i%count) }
			for i := range count {
				kind := pkg.Field
				if i%tc.stride == 0 {
					kind = pkg.Function
				}
				index.Nodes[ref(i)] = ir.Node{Node: ref(i).Node(), NodeKind: kind}
				for j := 1; j <= tc.fanout; j++ {
					relation := pkg.Reads
					if tc.name == "filtered" && j > 1 {
						relation = pkg.Declares
					}
					index.Edges = append(index.Edges, ir.Edge{Edge: ref(i).To(ref(i + j)), RelationKind: relation})
				}
			}
			view, err := (&ir.Result{Index: index}).EmitIndex(b.Context())
			if err != nil {
				b.Fatal(err)
			}
			plan := New(view, Policy{NodeKinds: []pkg.NodeKind{pkg.Function}, IncludeDependencyBridges: true}, 1<<30)
			b.ReportAllocs()
			for b.Loop() {
				if err := plan.Analyze(b.Context()); err != nil {
					b.Fatal(err)
				}
				if len(plan.selected) != count {
					b.Fatal(plan.Report)
				}
				plan.Release()
			}
		})
	}
}
