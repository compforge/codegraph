package engine

import (
	"reflect"
	"slices"
	"testing"

	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=The same uses query finds a local name before and after refinement.
// +link=component://docs/backend/query.md#按依赖查询
func TestDependencyRefinement(t *testing.T) {
	docs := []Document{
		{Path: "run.go", Content: []byte("package p\nvar limit = 1\nfunc run() int { send(); return limit + remote }")},
		{Path: "lib.go", Content: []byte("package p\nvar remote = 2\nfunc send() {}")},
	}
	var before pkg.Relation
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		g, _, err := Analyze(t.Context(), "snapshot", docs, Options{Level: level})
		if err != nil {
			t.Fatal(err)
		}
		id := g.Find("run.go", pkg.Function, "run")[0].ID
		edges := g.RelationsFrom(id, pkg.Uses, pkg.Calls)
		if len(edges) != 3 {
			t.Fatalf("%s dependencies: %+v", level, edges)
		}
		wantGeneric := 0
		for _, r := range edges {
			target, _ := g.Node(r.Target)
			want := pkg.Reads
			switch target.Name {
			case "limit":
				if level == analysis.O1 {
					want = pkg.Uses
					wantGeneric++
					before = r
				} else if r.Target != before.Target || r.Source != before.Source || r.Location != before.Location || !reflect.DeepEqual(r.Evidence, before.Evidence) {
					t.Fatalf("refinement changed the binding: %+v vs %+v", before, r)
				}
			case "send":
				want = pkg.Calls
			case "remote":
			default:
				t.Fatal(target)
			}
			if r.Kind != want || !r.Kind.IsUse() || len(r.Evidence) != 1 || !reflect.DeepEqual(g.RelationsTo(r.Target, pkg.Uses), []pkg.Relation{r}) {
				t.Fatal(level, r)
			}
		}
		rows := query(t, g, "MATCH (s)-[r]->(t) WHERE r.uses = true RETURN r.id AS id", nil)
		if len(rows) != len(edges) {
			t.Fatalf("%s uses rows: %v", level, rows)
		}
		for _, r := range edges {
			if !slices.ContainsFunc(rows, func(row map[string]any) bool { return row["id"] == r.ID }) {
				t.Fatal(rows, r)
			}
		}
		if rows := query(t, g, "MATCH ()-[r:uses]->() RETURN r.id AS id", nil); len(rows) != wantGeneric {
			t.Fatal(rows)
		}
	}
}

// +case=An import alone justifies document adjacency but not a direct symbol use.
func TestUseExpansion(t *testing.T) {
	seeds := []Document{{Path: "app.ts", Content: []byte(`import "./init"; import { run } from "./lib"; run()`)}}
	expansion := DocumentExpansion{Policy: DirectDependencies, SourceKinds: []pkg.RelationKind{pkg.Uses}, Candidates: []Document{
		{Path: "init.ts", Content: []byte("export const value = 1")},
		{Path: "lib.ts", Content: []byte("export function run() {}")},
	}}
	_, report, err := AnalyzeLocal(t.Context(), "snapshot", seeds, expansion, Options{Level: analysis.O1})
	if err != nil || !slices.Equal(report.Added, []string{"lib.ts"}) {
		t.Fatal(report.Added, err)
	}
}
