package ir

import (
	"reflect"
	"testing"
)

func TestRelationOccurrenceAndEvidence(t *testing.T) {
	source, target := DocumentRef("a"), DocumentRef("b")
	edge := EdgeProof{
		Key:      EdgeKey{Source: source, Target: target, Kind: "calls", Path: "a", Span: Span{1, 3}},
		Evidence: Evidence{Confidence: "constrained", Basis: "name"},
	}
	exact := edge
	exact.Evidence.Confidence = "exact"
	exact.Evidence.Basis = "binding"
	otherKind := edge
	otherKind.Key.Kind = "references"
	otherSite := edge
	otherSite.Key.Span = Span{5, 7}
	if edge.Key != exact.Key || edge.Key == otherKind.Key || edge.Key == otherSite.Key {
		t.Fatal("edge key must distinguish roles and occurrences, independent of proof")
	}
	run := func(input []EdgeProof) *Graph {
		x := NewSources(AnalysisScope{})
		for _, e := range input {
			x.AddEvidence(e.Key, e.Evidence)
		}
		return x
	}
	a := run([]EdgeProof{edge, exact, edge, otherKind, otherSite})
	b := run([]EdgeProof{exact, edge, otherKind, otherSite})
	if !reflect.DeepEqual(a.Edges, b.Edges) || len(a.Edges) != 3 || a.EvidenceCount != 4 {
		t.Fatalf("unstable merge: %#v %#v", a, b)
	}
	if a.Edges[0].Confidence != "exact" || len(a.Edges[0].Evidence) != 2 {
		t.Fatal(a.Edges)
	}
	next := edge
	next.Evidence.Basis = "another_candidate"
	c := run([]EdgeProof{edge, next})
	if c.Edges[0].Confidence != "constrained" {
		t.Fatal(c.Edges)
	}
	conflict := exact
	conflict.Key.Target = DocumentRef("c")
	a.AddEvidence(conflict.Key, conflict.Evidence)
	if len(a.Conflicts()) != 1 {
		t.Fatal(a.Conflicts())
	}
}

func TestConfidenceDerivedFromAllEvidence(t *testing.T) {
	for _, best := range []Confidence{Speculative, Constrained, Exact} {
		x := NewSources(AnalysisScope{})
		key := EdgeKey{Source: DocumentRef("a"), Target: DocumentRef("b"), Kind: "calls"}
		x.AddEvidence(key, Evidence{Basis: "same_rule", Confidence: Speculative})
		x.AddEvidence(key, Evidence{Basis: "same_rule", Confidence: best})
		x.AddEvidence(key, Evidence{Basis: "other_rule", Confidence: Speculative})
		if len(x.Edges) != 1 || x.Edges[0].Confidence != best {
			t.Fatal(x.Edges)
		}
		key.Target = DocumentRef("c")
		x.AddEvidence(key, Evidence{Basis: "bounded", Confidence: Constrained})
		if len(x.Conflicts()) != 0 {
			t.Fatal("lower-tier alternative was a conflict")
		}
	}
}

// +case=Evidence replay is free at the budget boundary. Rejecting the first
// proof of another relation leaves no empty edge or lookup entry behind.
// +link=component://docs/resource.md#关系存储
func TestAddEvidenceBudget(t *testing.T) {
	x := NewGraph(AnalysisScope{}, Limits{Evidence: 1})
	key := EdgeKey{Source: DocumentRef("app"), Target: DocumentRef("lib"), Kind: "calls", Path: "app", Span: Span{1, 2}}
	at := SourceLocation{Path: "lib", Span: Span{5, 7}}
	proof := Evidence{Basis: "binding", Confidence: Exact, Location: &at}
	id := x.AddEvidence(key, proof)
	other := at
	proof.Location = &other
	if id != 0 || x.AddEvidence(key, proof) != id || x.Err() != nil || x.EvidenceCount != 1 {
		t.Fatal(x.Edges, x.Err())
	}
	at.Path = "changed"
	if edge := x.Edges[id]; edge.Key() != key || edge.Evidence[0].Location.Path != "lib" {
		t.Fatal(edge)
	}
	key.Span = Span{3, 4}
	if got := x.AddEvidence(key, proof); got != -1 || x.Err() == nil || len(x.Edges) != 1 {
		t.Fatal(got, x.Edges, x.Err())
	}
	if _, ok := x.EdgeID(key); ok {
		t.Fatal("rejected edge registered")
	}
}

func TestBindingRoutesAndAmbiguity(t *testing.T) {
	x := NewSources(AnalysisScope{})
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
	x := NewSources(AnalysisScope{})
	x.GrowEdges(2)
	a := EdgeProof{
		Key:      EdgeKey{Source: DocumentRef("a"), Target: DocumentRef("b"), Kind: "calls", Path: "a"},
		Evidence: Evidence{Confidence: Constrained, Basis: "name"},
	}
	b := a
	b.Key.Target = DocumentRef("c")
	x.AddEvidence(a.Key, a.Evidence)
	slot, _, _ := x.edgeSlot(b.Key)
	x.edgeIDs[slot] = 0 // Force the first probe for b to land on a.
	if _, ok := x.EdgeID(b.Key); ok {
		t.Fatal("unregistered edge matched another target")
	}
	x.AddEvidence(b.Key, b.Evidence)
	b.Evidence.Confidence, b.Evidence.Basis = Exact, "binding"
	x.AddEvidence(b.Key, b.Evidence)
	x.AddEvidence(b.Key, b.Evidence)
	if id, ok := x.EdgeID(b.Key); !ok || id != 1 || len(x.Edges) != 2 || x.EvidenceCount != 3 ||
		x.Edges[0].Confidence != Constrained || x.Edges[1].Confidence != Exact {
		t.Fatalf("collision changed identity or proofs: %+v", x.Edges)
	}
}

// +case=Growing a partially populated edge table preserves canonical IDs
// and reserves only the budget left after merging multiple proofs.
// +link=component://docs/resource.md#关系存储
func TestGrowEdges(t *testing.T) {
	for _, limits := range []Limits{{Relations: 3}, {Evidence: 4}} {
		x := NewGraph(AnalysisScope{}, limits)
		e := EdgeProof{
			Key:      EdgeKey{Source: DocumentRef("a"), Target: DocumentRef("b"), Kind: "calls"},
			Evidence: Evidence{Basis: "name", Confidence: Constrained},
		}
		x.AddEvidence(e.Key, e.Evidence)
		e.Evidence.Basis = "binding"
		x.AddEvidence(e.Key, e.Evidence)
		x.GrowEdges(100)
		if id, ok := x.EdgeID(e.Key); !ok || id != 0 || cap(x.Edges) != 3 || len(x.Edges) != 1 || len(x.Edges[0].Evidence) != 2 || x.EvidenceCount != 2 || x.Err() != nil {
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
