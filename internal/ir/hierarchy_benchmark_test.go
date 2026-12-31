package ir

import (
	"testing"

	"github.com/compforge/codegraph/pkg"
)

// Measure hierarchy preparation separately from the binding and edge tables
// shared by direct compilation and checkpoint restoration.
func BenchmarkTypeHierarchy(b *testing.B) {
	const count = 4096
	for _, tc := range []struct {
		name      string
		fanout    int
		propagate bool
	}{
		{"chain", 1, false},
		{"tree", 4, false},
		{"models", 4, true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			const path = "types.ts"
			g := NewGraph(NewAnalysisScope(map[string]Facts{path: {Path: path}}), Limits{})
			ref := func(i int) Ref { return DeclarationRef(path, i) }
			for i := 0; i <= count; i++ {
				g.RegisterNode(Node{Node: ref(i).Node()})
			}
			for i := 1; i <= count; i++ {
				parent := (i - 1) / tc.fanout
				addClause(g, EdgeProof{Key: EdgeKey{Source: ref(i), Target: ref(parent), Kind: pkg.Extends}, Evidence: Evidence{Confidence: Exact}})
			}
			b.Run("prepare", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if tc.propagate {
						g.Preparation.DeclarationBases = map[Ref]string{ref(0): "model"}
					}
					if err := g.IndexHierarchy(b.Context()); err != nil {
						b.Fatal(err)
					}
					if tc.propagate && len(g.Preparation.DeclarationBases) != count+1 {
						b.Fatal("incomplete propagation")
					}
					g.Resolution.Hierarchy = nil
					// Measure cold preparation on every iteration.
					g.Topology().Release()
				}
			})
			if tc.fanout == 1 {
				b.Run("base_path", func(b *testing.B) {
					if err := g.IndexHierarchy(b.Context()); err != nil {
						b.Fatal(err)
					}
					b.ReportAllocs()
					for b.Loop() {
						got, err := g.Resolution.Hierarchy.BasePath(b.Context(), ref(count), ref(0), func(int) error { return nil })
						if err != nil || len(got) != count {
							b.Fatal(len(got), err)
						}
					}
				})
			}
		})
	}
}
