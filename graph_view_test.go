package codegraph_test

import (
	"reflect"
	"slices"
	"testing"

	cg "github.com/compforge/codegraph"
)

// +case=Scoped reads keep isolates and parallel calls while dropping edges with an endpoint outside the view.
// +link=component://docs/backend/graph.md#按范围读取
func TestPublishedGraphViews(t *testing.T) {
	g, _, err := cg.Analyze(t.Context(), "views", []cg.Document{
		{Path: "main.ts", Content: []byte("import { run } from './lib/run'; export function main(){ run(); run() }")},
		{Path: "lib/run.ts", Content: []byte("export function run(){}")},
		{Path: "lib/alone.ts", Content: []byte("export function alone(){}")},
	}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var facts cg.GraphFacts = g.Facts()
	n, r := facts.Size()
	if n != len(g.Nodes()) || r != len(g.Relations()) {
		t.Fatal(n, r)
	}
	for _, v := range []cg.GraphView{facts.View(), facts.Symbols(), facts.Documents(), facts.Directories()} {
		nodes := map[string]bool{}
		for node := range v.Nodes() {
			nodes[node.ID] = true
		}
		for edge := range v.Relations() {
			if !nodes[edge.Source] || !nodes[edge.Target] {
				t.Fatalf("missing endpoint: %+v", edge)
			}
		}
	}
	calls := slices.Collect(g.Symbols().Relations(cg.Calls))
	if len(calls) != 2 || calls[0].ID >= calls[1].ID {
		t.Fatal(calls)
	}
	lib := func(path string) bool { return path == "lib" || path == "lib/run.ts" || path == "lib/alone.ts" }
	if got := slices.Collect(g.Symbols().Within(lib).Relations(cg.Calls)); len(got) != 0 {
		t.Fatal(got)
	}
	docs := g.Documents().Within(lib)
	if got := slices.Collect(docs.Nodes()); len(got) != 2 {
		t.Fatal(got)
	}
	if got := slices.Collect(docs.Within(func(path string) bool { return path == "main.ts" }).Nodes()); len(got) != 0 {
		t.Fatal(got)
	}
	if got := slices.Collect(docs.Relations()); len(got) != 0 {
		t.Fatal(got)
	}
	for _, v := range []cg.GraphView{g.Documents(), g.Directories()} {
		edges := slices.Collect(v.Relations(cg.DependsOn))
		if len(edges) != 1 || !slices.Contains(edges[0].SourceRelationIDs, calls[0].ID) || !slices.Contains(edges[0].SourceRelationIDs, calls[1].ID) {
			t.Fatal(edges)
		}
		edges[0].SourceRelationIDs[0] = "changed"
		for edge := range v.Relations(cg.DependsOn) {
			if slices.Contains(edge.SourceRelationIDs, "changed") {
				t.Fatal("shared proof list")
			}
			break
		}
	}
	edge, ok := g.SourceRelation(calls[0].ID)
	if !ok || !reflect.DeepEqual(edge, calls[0]) {
		t.Fatal(edge)
	}
	calls[0].Evidence[0].Basis = "mutated"
	if again, _ := g.SourceRelation(edge.ID); !reflect.DeepEqual(again, edge) {
		t.Fatal("shared evidence")
	}
	for node := range docs.Nodes() {
		node.Location.Path = "mutated"
		if original, _ := g.Node(node.ID); original.Location.Path == "mutated" {
			t.Fatal("shared location")
		}
		break
	}
	if _, ok := g.SourceRelation("missing"); ok {
		t.Fatal("invented proof")
	}
}
