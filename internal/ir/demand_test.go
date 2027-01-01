package ir

import (
	"reflect"
	"testing"
)

// +case=The same import paths may arrive in any batch order. Repeated
// paths and weaker requirements must not trigger another discovery wave.
// +link=component://docs/ir/README.md#导入完整性
func TestDemandMerge(t *testing.T) {
	demands := []Demand{
		{},
		{Kind: NamedExports, Names: map[string]bool{"save": true}},
		{Kind: NamedExports, Names: map[string]bool{"load": true}},
		{Kind: AllExports},
		{Kind: DependencyClosure},
	}
	join := func(a, b Demand) Demand {
		var result Demand
		result.Merge(a)
		changed := result.Merge(b)
		if changed == reflect.DeepEqual(result, a) || result.Merge(b) {
			t.Fatalf("merge(%v, %v) = %v, changed=%t", a, b, result, changed)
		}
		return result
	}
	for _, a := range demands {
		for _, b := range demands {
			ab := join(a, b)
			if !reflect.DeepEqual(ab, join(b, a)) || ab.Kind != max(a.Kind, b.Kind) {
				t.Fatalf("inconsistent demand for %v and %v: %v", a, b, ab)
			}
			for _, c := range demands {
				if !reflect.DeepEqual(join(ab, c), join(a, join(b, c))) {
					t.Fatalf("grouping changed demand for %v, %v, %v", a, b, c)
				}
			}
		}
	}
}

func TestDocumentDemand(t *testing.T) {
	g := NewSources(AnalysisScope{})
	save := Demand{Kind: NamedExports, Names: map[string]bool{"save": true}}
	g.Require("a.ts", save)
	g.Require("b.ts", save)
	g.AddDocument(Facts{Path: "a.ts"})
	if !g.Require("a.ts", Demand{Kind: NamedExports, Names: map[string]bool{"load": true}}) {
		t.Fatal("new export did not widen demand")
	}
	if got := g.Demand("a.ts").Names; len(got) != 2 || !got["save"] || !got["load"] {
		t.Fatalf("merged names = %v", got)
	}
	if len(save.Names) != 1 || g.Demand("b.ts").Names["load"] || g.ForkSources().Demand("a.ts").Kind != NoDemand {
		t.Fatal("demand escaped the source document")
	}
}
