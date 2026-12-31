package ir

import (
	"reflect"
	"testing"
)

func TestRelationOccurrenceAndEvidence(t *testing.T) {
	source, target := DocumentRef("a"), DocumentRef("b")
	edge := Edge{Edge: source.To(target), RelationKind: "calls", Path: "a", Span: Span{1, 3}, Confidence: "constrained", Basis: "name"}
	exact := edge
	exact.Confidence = "exact"
	exact.Basis = "binding"
	otherKind := edge
	otherKind.RelationKind = "references"
	otherSite := edge
	otherSite.Span = Span{5, 7}
	if edge.Key() != exact.Key() || edge.Key() == otherKind.Key() || edge.Key() == otherSite.Key() {
		t.Fatal("edge key must distinguish roles and occurrences, independent of proof")
	}
	run := func(input []Edge) *Index {
		x := NewIndex(nil)
		for _, e := range input {
			x.Add(e)
		}
		return x
	}
	a := run([]Edge{edge, exact, edge, otherKind, otherSite})
	b := run([]Edge{exact, edge, otherKind, otherSite})
	if !reflect.DeepEqual(a.Edges, b.Edges) || len(a.Edges) != 3 || a.EvidenceCount != 4 {
		t.Fatalf("unstable merge: %#v %#v", a, b)
	}
	if a.Edges[0].Confidence != "exact" || len(a.Edges[0].Evidence) != 2 {
		t.Fatal(a.Edges)
	}
	next := edge
	next.Basis = "another_candidate"
	c := run([]Edge{edge, next})
	if c.Edges[0].Confidence != "constrained" {
		t.Fatal(c.Edges)
	}
	conflict := exact
	conflict.Target = DocumentRef("c")
	a.Add(conflict)
	if len(a.Conflicts()) != 1 {
		t.Fatal(a.Conflicts())
	}
}

func TestConfidenceDerivedFromAllEvidence(t *testing.T) {
	for _, best := range []Confidence{Speculative, Constrained, Exact} {
		x := NewIndex(nil)
		e := Edge{Edge: DocumentRef("a").To(DocumentRef("b")), RelationKind: "calls", Confidence: Exact,
			Evidence: []Evidence{{Basis: "same_rule", Confidence: Speculative}, {Basis: "same_rule", Confidence: best}}}
		x.Add(e)
		// An explicit proof list is authoritative even if the edge field disagrees.
		if x.Edges[0].Confidence != best {
			t.Fatal(x.Edges)
		}
		e.Evidence = []Evidence{{Basis: "other_rule", Confidence: Speculative}}
		x.Add(e)
		if len(x.Edges) != 1 || x.Edges[0].Confidence != best {
			t.Fatal(x.Edges)
		}
		alternative := e
		alternative.Target = DocumentRef("c")
		alternative.Evidence = []Evidence{{Basis: "bounded", Confidence: Constrained}}
		x.Add(alternative)
		if len(x.Conflicts()) != 0 {
			t.Fatal("lower-tier alternative was a conflict")
		}
	}
}

func TestBindingRoutesAndAmbiguity(t *testing.T) {
	x := NewIndex(nil)
	a, b := DocumentRef("a"), DocumentRef("b")
	got := x.UniqueBindingTargets([]BindingTarget{{a, Speculative}, {a, Exact}})
	if len(got) != 1 || got[0].Confidence != Exact {
		t.Fatal(got)
	}
	got = x.UniqueBindingTargets([]BindingTarget{{a, Exact}, {b, Speculative}})
	if len(got) != 2 || got[0].Confidence != Constrained || got[1].Confidence != Speculative {
		t.Fatal(got)
	}
	for _, c := range []Confidence{Constrained, Speculative} {
		if x.TargetState([]BindingTarget{{a, c}}) != Candidates {
			t.Fatal(c)
		}
	}
}

// +case=Multiple callable targets consume one atomic evidence budget.
// +link=component://docs/ir/README.md#共享索引
func TestCallableEvidenceBudget(t *testing.T) {
	g := NewGraph(AnalysisScope{}, Limits{})
	at := SourceLocation{Path: "main.go", Span: Span{Start: 15, End: 16}}
	b := CallableBinding{Targets: []BindingTarget{{Ref: DeclarationRef("api.go", 0), Confidence: Constrained}, {Ref: DeclarationRef("api.go", 1), Confidence: Constrained}}}
	if err := g.BindCallable(at, b, 1); err != ErrEvidenceLimit || g.ProofCount() != 0 || len(g.Resolution.Callables) != 0 {
		t.Fatalf("partial binding: %v %+v", err, g.Resolution.Callables)
	}
	if err := g.BindCallable(at, b, 2); err != nil || g.ProofCount() != 2 {
		t.Fatalf("binding cost: %v %d", err, g.ProofCount())
	}
}

// +case=Even if the first slot is occupied by another identity, lookup,
// registration and subsequent proof aggregation agree on the exact edge.
// +link=component://docs/resource.md#关系存储
func TestEdgeIdentityCollision(t *testing.T) {
	x := NewIndex(nil)
	x.GrowEdges(2)
	a := Edge{Edge: DocumentRef("a").To(DocumentRef("b")), RelationKind: "calls", Path: "a", Confidence: Constrained, Basis: "name"}
	b := a
	b.Target = DocumentRef("c")
	x.Add(a)
	slot, _, _ := x.edgeSlot(b.Key())
	x.edgeIDs[slot] = 0 // Force the first probe for b to land on a.
	if _, ok := x.EdgeID(b); ok {
		t.Fatal("unregistered edge matched another target")
	}
	x.Add(b)
	b.Confidence, b.Basis = Exact, "binding"
	x.Add(b)
	x.Add(b)
	if id, ok := x.EdgeID(b); !ok || id != 1 || len(x.Edges) != 2 || x.EvidenceCount != 3 ||
		x.Edges[0].Confidence != Constrained || x.Edges[1].Confidence != Exact {
		t.Fatalf("collision changed identity or proofs: %+v", x.Edges)
	}
}

// +case=Growing a partially populated edge table preserves canonical IDs
// and reserves only the budget left after merging multiple proofs.
// +link=component://docs/resource.md#关系存储
func TestGrowEdges(t *testing.T) {
	for _, limits := range []Limits{{Relations: 3}, {Evidence: 4}} {
		x := NewGraph(AnalysisScope{}, limits).Index
		e := Edge{Edge: DocumentRef("a").To(DocumentRef("b")), RelationKind: "calls", Basis: "name", Confidence: Constrained}
		x.Add(e)
		e.Basis = "binding"
		x.Add(e)
		x.GrowEdges(100)
		if id, ok := x.EdgeID(e); !ok || id != 0 || cap(x.Edges) != 3 || len(x.Edges) != 1 || len(x.Edges[0].Evidence) != 2 || x.EvidenceCount != 2 || x.Err() != nil {
			t.Fatalf("limits=%+v id=%d found=%t capacity=%d edges=%+v evidence=%d err=%v", limits, id, ok, cap(x.Edges), x.Edges, x.EvidenceCount, x.Err())
		}
		first := &x.Edges[0]
		x.GrowEdges(1)
		if first != &x.Edges[0] {
			t.Fatal("reallocated despite spare capacity")
		}
	}
}

// +case=Evidence identity uses the optional location value, independent of
// pointer identity. Distinct confidence levels are separate proofs.
// +link=component://docs/resource.md#结构化身份与图-id
func TestEvidenceKey(t *testing.T) {
	a := Evidence{Basis: "binding", Confidence: Exact, Location: &SourceLocation{Path: "a"}}
	b := a
	b.Location = &SourceLocation{Path: "a"}
	if a.Key() != b.Key() {
		t.Fatal("equal evidence has different keys")
	}
	b.Confidence = Constrained
	if a.Key() == b.Key() {
		t.Fatal("confidence lost")
	}
	if (Evidence{}).Key() == (Evidence{Location: &SourceLocation{}}).Key() {
		t.Fatal("missing location treated as zero location")
	}
}
