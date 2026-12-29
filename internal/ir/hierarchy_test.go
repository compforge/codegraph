package ir

import (
	"context"
	"reflect"
	"testing"
)

func TestMethodDerivationKeepsWeakestPremiseAndStrongestRoute(t *testing.T) {
	f := Facts{Path: "a", Declarations: []Declaration{{Name: "run", Kind: "method"}}}
	x := NewIndex(map[string]Facts{"a": f})
	method := DeclarationRef("a", 0)
	a, b, c, d := SyntheticRef("a"), SyntheticRef("b"), SyntheticRef("c"), SyntheticRef("d")
	x.RegisterEntities(Organization{Entities: []Entity{{Ref: method, Name: "run"}}})
	x.Add(Edge{Source: d, Target: method, Kind: "contains", Confidence: Exact, Basis: "member"})
	// Two routes converge; the stronger one is deliberately visited second.
	for _, e := range []Edge{
		{Source: a, Target: b, Kind: "extends", Confidence: Exact},
		{Source: b, Target: d, Kind: "extends", Confidence: Speculative},
		{Source: a, Target: c, Kind: "extends", Confidence: Constrained},
		{Source: c, Target: d, Kind: "extends", Confidence: Exact},
		{Source: d, Target: a, Kind: "extends", Confidence: Exact},
	} {
		x.Add(e)
	}
	g := &Graph{Result: Result{Index: x}}
	if err := g.IndexHierarchy(t.Context()); err != nil {
		t.Fatal(err)
	}
	m := g.Resolution.Hierarchy
	lookup := func(roots []BindingTarget) []MethodTarget {
		t.Helper()
		got, err := m.Lookup(context.Background(), roots, "run", func(Ref) bool { return true }, 10)
		if err != nil || len(got) != 1 || !got[0].Inherited || got[0].Ref != method {
			t.Fatalf("%+v %v", got, err)
		}
		return got
	}
	first := lookup([]BindingTarget{{a, Exact}})
	if first[0].Confidence != Constrained {
		t.Fatal(first)
	}
	m.clauses[a][0], m.clauses[a][1] = m.clauses[a][1], m.clauses[a][0]
	if got := lookup([]BindingTarget{{a, Exact}}); !reflect.DeepEqual(first, got) {
		t.Fatal(first, got)
	}
	if got := lookup([]BindingTarget{{a, Speculative}}); got[0].Confidence != Speculative {
		t.Fatal(got)
	}
}

// +case=Only extends permits inherited member lookup. Contracts derived later cannot change the hierarchy.
func TestHierarchySeparatesClausesFromMethodContracts(t *testing.T) {
	g := NewGraph(NewAnalysisScope(map[string]Facts{}), Limits{})
	class, contract, method := SyntheticRef("C"), SyntheticRef("I"), SyntheticRef("send")
	g.Index.RegisterEntities(Organization{Entities: []Entity{{Ref: method, Name: "send"}}})
	g.Index.Add(Edge{Source: contract, Target: method, Kind: "contains", Confidence: Exact})
	g.Index.Add(Edge{Source: class, Target: contract, Kind: "implements", Confidence: Exact})
	if err := g.IndexHierarchy(t.Context()); err != nil {
		t.Fatal(err)
	}
	g.Index.Add(Edge{Source: method, Target: contract, Kind: "implements", Confidence: Constrained})
	for range g.Resolution.Hierarchy.Clauses(method) {
		t.Fatal("derived contract became a type clause")
	}
	found, err := g.Resolution.Hierarchy.LookupMember(t.Context(), []BindingTarget{{class, Exact}}, "send", func(Ref) bool { return true }, 10)
	if err != nil || len(found) != 0 {
		t.Fatalf("implements exposed an inherited member: %v %v", found, err)
	}
}

// +case=Only an unambiguous extends path supplies type arguments, in
// base-to-receiver order. Budget exhaustion cannot yield a partial path.
// +link=component://docs/compiler/analysis.md#泛型实例化
func TestGenericBasePath(t *testing.T) {
	child, left, right, base := SyntheticRef("child"), SyntheticRef("left"), SyntheticRef("right"), SyntheticRef("base")
	for _, tc := range []struct {
		name   string
		extra  []Edge
		unique bool
	}{
		{"single", []Edge{{Source: child, Target: base, Kind: "implements"}}, true},
		{"diamond", []Edge{{Source: child, Target: right, Kind: "extends"}, {Source: right, Target: base, Kind: "extends"}}, false},
		{"cycle", []Edge{{Source: left, Target: child, Kind: "extends"}}, false},
		{"unrelated base", []Edge{{Source: child, Target: right, Kind: "extends"}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := NewGraph(NewAnalysisScope(map[string]Facts{}), Limits{})
			outer := Edge{Source: child, Target: left, Kind: "extends"}
			inner := Edge{Source: left, Target: base, Kind: "extends"}
			g.Index.Add(outer)
			g.Index.Add(inner)
			for _, edge := range tc.extra {
				g.Index.Add(edge)
			}
			if err := g.IndexHierarchy(t.Context()); err != nil {
				t.Fatal(err)
			}
			budget := NewValueGraph(1)
			if got, err := g.Resolution.Hierarchy.BasePath(t.Context(), child, base, budget.Charge); err == nil || got != nil {
				t.Fatal(got, err)
			}
			budget = NewValueGraph(8)
			got, err := g.Resolution.Hierarchy.BasePath(t.Context(), child, base, budget.Charge)
			var want []Edge
			if tc.unique {
				want = []Edge{g.Index.Edges[1], g.Index.Edges[0]}
			}
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatal(got, err)
			}
		})
	}
}

// +case=Only a unique chain of extends clauses inherits an external instance model.
// +link=component://docs/frontend/typescript.md#声明环境
func TestDeclarationEnvironmentHierarchy(t *testing.T) {
	base, mid, child := DeclarationRef("a", 0), DeclarationRef("a", 1), DeclarationRef("a", 2)
	contract, branch := DeclarationRef("a", 3), DeclarationRef("a", 4)
	cycle := DeclarationRef("a", 5)
	idx := NewIndex(map[string]Facts{})
	idx.Edges = []Edge{
		{Source: child, Target: mid, Kind: "extends"},
		{Source: mid, Target: base, Kind: "extends"},
		{Source: mid, Target: contract, Kind: "implements"},
		{Source: contract, Target: base, Kind: "implements"},
		{Source: branch, Target: mid, Kind: "extends"},
		{Source: branch, Target: contract, Kind: "extends"},
		{Source: cycle, Target: cycle, Kind: "extends"},
	}
	g := &Graph{Result: Result{Index: idx}, Preparation: Preparation{DeclarationBases: map[Ref]string{base: "tool"}}}
	if err := g.IndexHierarchy(t.Context()); err != nil {
		t.Fatal(err)
	}
	want := map[Ref]string{base: "tool", mid: "tool", child: "tool"}
	if !reflect.DeepEqual(g.Preparation.DeclarationBases, want) {
		t.Fatalf("bases = %v, want %v", g.Preparation.DeclarationBases, want)
	}
}
