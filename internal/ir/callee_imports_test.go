package ir

import (
	"fmt"
	"testing"

	"github.com/compforge/codegraph/pkg"
)

// Measure the additional cost of tracing one call after solving. Preparation
// (including any topology requested by another pass) is outside the timer.
func BenchmarkCalleeImports(b *testing.B) {
	for _, mode := range []string{"unindexed", "indexed"} {
		b.Run(mode, func(b *testing.B) {
			root := Facts{Path: "app.ts", Imports: []Import{{}}}
			for i := range 256 {
				root.Imports[0].Bindings = append(root.Imports[0].Bindings, ImportBinding{Name: fmt.Sprintf("item%d", i)})
			}
			api := Facts{Path: "api.ts", Imports: []Import{{Bindings: []ImportBinding{{Name: "item0", ReExport: true}}}}}
			g := moduleIndex(b, map[string]Facts{root.Path: root, api.Path: api})
			g.ResolveModule(root, 0, ModuleMatch{Documents: []string{api.Path}})
			g.ResolveModule(api, 0, ModuleMatch{})
			start, end := ImportItemRef(root.Path, 0, 0), ImportItemRef(api.Path, 0, 0)
			for i := range root.Imports[0].Bindings {
				source := ImportItemRef(root.Path, 0, i)
				g.Edges = append(g.Edges, Edge{Edge: source.To(end), RelationKind: pkg.Aliases, Confidence: Exact})
			}
			caller := DeclarationRef(root.Path, 0)
			for i := range 4096 {
				g.Edges = append(g.Edges, Edge{Edge: DeclarationRef(root.Path, i+1).To(caller), RelationKind: pkg.Reads})
			}
			if mode == "indexed" {
				if _, err := g.Topology().forward(b.Context()); err != nil {
					b.Fatal(err)
				}
			}
			query := g.CalleeQuery(caller)
			g.FinishResolution()
			use := Use{UseSite: UseSite{Form: pkg.Calls, Owner: 0}, Direct: &start}
			use.Status = pkg.StatusUnresolved
			g.Uses = map[string][]Use{root.Path: {use}}
			b.ReportAllocs()
			for b.Loop() {
				count := 0
				for site := range query.MissingImports(&g.Result) {
					if site != (ImportID{Path: api.Path, Ordinal: 0}) {
						b.Fatal(site)
					}
					count++
				}
				if count != 1 {
					b.Fatalf("got %d sites", count)
				}
			}
		})
	}
}
