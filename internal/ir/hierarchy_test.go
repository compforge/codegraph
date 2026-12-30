package ir

import (
	"context"
	"reflect"
	"testing"
)

func addClause(g *Graph, e Edge) {
	path := e.Source.Path
	f := g.Index.Files[path]
	ordinal := len(f.TypeRelations)
	e.Path = path
	e.Span = Span{Start: ordinal, End: ordinal + 1}
	f.TypeRelations = append(f.TypeRelations, TypeRelation{Owner: e.Source.Declaration, Kind: string(e.Kind), Span: e.Span})
	g.Index.Files[path] = f
	g.Index.Add(e)
	g.Uses[path] = append(g.Uses[path], Use{UseSite: UseSite{Owner: e.Source.Declaration, Ordinal: ordinal, Form: e.Kind},
		Bindings: []UseBinding{{Target: e.Target, Confidence: e.Confidence, Roles: RoleType, Basis: e.Basis}}})
}

// +case=The hierarchy exists before name binding. Later aliases can reveal
// members without introducing bases or upgrading a weak proof.
// +link=component://docs/compiler/analysis.md#直接类型别名
func TestAliasMemberLookup(t *testing.T) {
	g := NewGraph(NewAnalysisScope(map[string]Facts{}), Limits{})
	owner, account, user := DeclarationRef("api", 0), DeclarationRef("api", 1), DeclarationRef("user", 0)
	child, field := DeclarationRef("child", 0), DeclarationRef("user", 1)
	g.Index.RegisterEntities(Organization{Entities: []Entity{
		{Ref: owner, Kind: "TypeAlias"}, {Ref: account, Kind: "TypeAlias"},
		{Ref: user, Kind: "Class"}, {Ref: field, Name: "id", Kind: "Field"},
	}})
	g.Index.Add(Edge{Source: user, Target: field, Kind: "contains", Confidence: Exact})
	addClause(g, Edge{Source: child, Target: user, Kind: "extends", Confidence: Exact})
	if err := g.IndexHierarchy(t.Context()); err != nil {
		t.Fatal(err)
	}
	lookup := func(roots ...Ref) []MethodTarget {
		t.Helper()
		var inputs []BindingTarget
		for _, root := range roots {
			inputs = append(inputs, BindingTarget{Ref: root, Confidence: Exact})
		}
		got, err := g.Resolution.Hierarchy.LookupMember(t.Context(), inputs, "id", func(Ref) bool { return true }, 1)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	g.Index.Add(Edge{Source: owner, Target: account, Kind: "aliases", Confidence: Exact})
	if got := lookup(owner); len(got) != 0 {
		t.Fatalf("incomplete alias yielded %v", got)
	}
	g.Index.Add(Edge{Source: account, Target: user, Kind: "aliases", Confidence: Constrained})
	if got := lookup(owner); len(got) != 1 || got[0].Ref != field || got[0].Inherited || got[0].Confidence != Constrained {
		t.Fatalf("direct alias member: %v", got)
	}
	if got := lookup(child, owner); len(got) != 1 || got[0].Inherited || got[0].Confidence != Exact {
		t.Fatalf("stronger inherited route hid direct route: %v", got)
	}
	g.Index.Add(Edge{Source: account, Target: child, Kind: "aliases", Confidence: Exact})
	if got := lookup(owner); len(got) != 0 {
		t.Fatalf("conflicting aliases yielded %v", got)
	}
}

func TestMethodDerivationKeepsWeakestPremiseAndStrongestRoute(t *testing.T) {
	f := Facts{Path: "a", Declarations: []Declaration{{Name: "run", Kind: "method"}}}
	method := DeclarationRef("a", 0)
	a, b, c, d := DeclarationRef("types", 0), DeclarationRef("types", 1), DeclarationRef("types", 2), DeclarationRef("types", 3)
	// Two routes converge; the stronger one is deliberately visited second.
	edges := []Edge{
		{Source: a, Target: b, Kind: "extends", Confidence: Exact},
		{Source: b, Target: d, Kind: "extends", Confidence: Speculative},
		{Source: a, Target: c, Kind: "extends", Confidence: Constrained},
		{Source: c, Target: d, Kind: "extends", Confidence: Exact},
		{Source: d, Target: a, Kind: "extends", Confidence: Exact},
	}
	build := func() *TypeHierarchy {
		g := NewGraph(NewAnalysisScope(map[string]Facts{"a": f}), Limits{})
		g.Index.RegisterEntities(Organization{Entities: []Entity{{Ref: method, Name: "run"}}})
		g.Index.Add(Edge{Source: d, Target: method, Kind: "contains", Confidence: Exact, Basis: "member"})
		for _, e := range edges {
			addClause(g, e)
		}
		if err := g.IndexHierarchy(t.Context()); err != nil {
			t.Fatal(err)
		}
		return g.Resolution.Hierarchy
	}
	m := build()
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
	edges[0], edges[2] = edges[2], edges[0]
	m = build()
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
	class, contract, method := DeclarationRef("types", 0), DeclarationRef("types", 1), DeclarationRef("types", 2)
	g.Index.RegisterEntities(Organization{Entities: []Entity{{Ref: method, Name: "send"}}})
	g.Index.Add(Edge{Source: contract, Target: method, Kind: "contains", Confidence: Exact})
	addClause(g, Edge{Source: class, Target: contract, Kind: "implements", Confidence: Exact})
	if err := g.IndexHierarchy(t.Context()); err != nil {
		t.Fatal(err)
	}
	g.Index.Add(Edge{Source: method, Target: contract, Kind: "implements", Confidence: Constrained})
	if err := g.IndexHierarchy(t.Context()); err != nil {
		t.Fatal(err)
	}
	for range g.Resolution.Hierarchy.Clauses(method) {
		t.Fatal("derived contract became a type clause")
	}
	var clauses int
	for _, e := range g.Resolution.Hierarchy.Clauses(class) {
		if e.Target != contract {
			t.Fatal(e)
		}
		clauses++
	}
	if clauses != 1 {
		t.Fatal(clauses)
	}
	found, err := g.Resolution.Hierarchy.LookupMember(t.Context(), []BindingTarget{{class, Exact}}, "send", func(Ref) bool { return true }, 10)
	if err != nil || len(found) != 0 {
		t.Fatalf("implements exposed an inherited member: %v %v", found, err)
	}
}

// +case=Reordered uses and repeated proofs retain one edge per source site in edge order.
func TestHierarchyClauseOrder(t *testing.T) {
	g := NewGraph(NewAnalysisScope(map[string]Facts{}), Limits{})
	owner := DeclarationRef("types", 0)
	clause := Edge{Source: owner, Target: DeclarationRef("types", 1), Kind: "extends", Confidence: Exact}
	addClause(g, clause)
	addClause(g, clause)
	uses := g.Uses["types"]
	uses[0], uses[1] = uses[1], uses[0]
	uses[0].Bindings = append(uses[0].Bindings, uses[0].Bindings[0])
	if err := g.IndexHierarchy(t.Context()); err != nil {
		t.Fatal(err)
	}
	var ids []int
	for id := range g.Resolution.Hierarchy.Clauses(owner) {
		ids = append(ids, id)
	}
	if !reflect.DeepEqual(ids, []int{0, 1}) {
		t.Fatal(ids)
	}
}

// +case=Only an unambiguous extends path supplies type arguments, in
// base-to-receiver order. Budget exhaustion cannot yield a partial path.
// +link=component://docs/compiler/analysis.md#泛型实例化
func TestGenericBasePath(t *testing.T) {
	child, left, right, base := DeclarationRef("types", 0), DeclarationRef("types", 1), DeclarationRef("types", 2), DeclarationRef("types", 3)
	for _, tc := range []struct {
		name   string
		extra  []Edge
		unique bool
	}{
		{"single", []Edge{{Source: child, Target: base, Kind: "implements"}}, true},
		{"parallel", []Edge{{Source: child, Target: left, Kind: "extends"}}, false},
		{"diamond", []Edge{{Source: child, Target: right, Kind: "extends"}, {Source: right, Target: base, Kind: "extends"}}, false},
		{"cycle", []Edge{{Source: left, Target: child, Kind: "extends"}}, false},
		{"unrelated base", []Edge{{Source: child, Target: right, Kind: "extends"}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := NewGraph(NewAnalysisScope(map[string]Facts{}), Limits{})
			outer := Edge{Source: child, Target: left, Kind: "extends"}
			inner := Edge{Source: left, Target: base, Kind: "extends"}
			addClause(g, outer)
			addClause(g, inner)
			for _, edge := range tc.extra {
				addClause(g, edge)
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
	g := NewGraph(NewAnalysisScope(map[string]Facts{}), Limits{})
	for _, e := range []Edge{
		{Source: child, Target: mid, Kind: "extends"},
		{Source: mid, Target: base, Kind: "extends"},
		{Source: mid, Target: contract, Kind: "implements"},
		{Source: contract, Target: base, Kind: "implements"},
		{Source: branch, Target: mid, Kind: "extends"},
		{Source: branch, Target: contract, Kind: "extends"},
		{Source: cycle, Target: cycle, Kind: "extends"},
	} {
		addClause(g, e)
	}
	g.Preparation.DeclarationBases = map[Ref]string{base: "tool"}
	if err := g.IndexHierarchy(t.Context()); err != nil {
		t.Fatal(err)
	}
	if g.Resolution.Hierarchy.graph.in.offsets != nil {
		t.Fatal("retained reverse index")
	}
	want := map[Ref]string{base: "tool", mid: "tool", child: "tool"}
	if !reflect.DeepEqual(g.Preparation.DeclarationBases, want) {
		t.Fatalf("bases = %v, want %v", g.Preparation.DeclarationBases, want)
	}
}
