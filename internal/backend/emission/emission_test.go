package emission

import (
	"testing"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +case:id=internal_kind_publication,expect=`Open enums allow internal extensions but the publication boundary rejects them`
func TestInternalKindsCannotPublish(t *testing.T) {
	a := &emitter{nodes: map[string]pkg.Node{}, relations: EdgeTable{}}
	if err := a.addNode(pkg.Node{Kind: pkg.NodeKind("binding_candidate")}); err == nil {
		t.Fatal("internal node accepted")
	}
	if err := a.addRelation(pkg.Relation{Kind: ir.NameUse}); err == nil {
		t.Fatal("internal relation accepted")
	}
}

// +case=Semantic findings preserve their source location and expose only public relations.
func TestFindingDiagnostic(t *testing.T) {
	f := ir.Facts{Path: "a", LineStarts: []int{0, 4}}
	for _, tc := range []struct{ input, want pkg.RelationKind }{
		{ir.CallTargetUse, pkg.Calls},
		{ir.NameUse, pkg.Reads},
		{ir.CompositeKeyUse, pkg.Reads},
		{ir.ReadWriteUse, pkg.Writes},
		{pkg.UsesType, pkg.UsesType},
		{"internal_candidate", ""},
	} {
		d := findingDiagnostic(f.SourceFile(), ir.Finding{Path: f.Path, Relation: string(tc.input), Span: ir.Span{Start: 5, End: 6}})
		if d.Relation != tc.want || d.Location.Path != "a" || d.Location.Line != 2 || d.Location.Column != 2 {
			t.Errorf("finding %q: got %+v", tc.input, d)
		}
	}
}

// +case=Shared proofs separate on append and locations require an exact match.
// +link=component://docs/resource.md#关系存储
func TestSharedEdgeData(t *testing.T) {
	a := &emitter{singleProofs: make(map[pkg.Evidence][]pkg.Evidence)}
	proofs := a.singleProof("binding", pkg.Exact)
	again := a.singleProof("binding", pkg.Exact)
	if &proofs[0] != &again[0] || a.singleProof("binding", pkg.Constrained)[0].Confidence != pkg.Constrained {
		t.Fatal("single proof must be shared only for the same basis and confidence")
	}
	extended := append(proofs, pkg.Evidence{Basis: "type"})
	extended[0].Basis = "changed"
	if again[0].Basis != "binding" {
		t.Fatal("additional proof modified the shared list")
	}
	source, target := pkg.Location{Path: "a", Line: 1}, pkg.Location{Path: "b", Line: 1}
	if edgeLocation(target, &source, &target) != &target || edgeLocation(source, &source, nil) != &source {
		t.Fatal("lost endpoint locations")
	}
	other := pkg.Location{Path: "a", Line: 2}
	if got := edgeLocation(other, &source, &target); got == nil || *got != other {
		t.Fatalf("lost occurrence location: %v", got)
	}
}

// +case=Physical and semantic edges share publication budgets. A repeated placement counts once.
// +link=component://docs/resource.md#关系存储
func TestPlacementBudget(t *testing.T) {
	a := &emitter{
		nodes:   map[string]pkg.Node{"a": {ID: "a"}, "b": {ID: "b"}, "c": {ID: "c"}},
		parents: make(map[string]string), relations: EdgeTable{},
		opts: Options{MaxEvidence: 1, MaxRelations: 2},
	}
	for _, parent := range []string{"missing", "b", "b"} {
		if err := a.locate("a", parent); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.locate("a", "c"); err == nil {
		t.Fatal("accepted a second parent")
	}
	r := pkg.Relation{Source: "a", Target: "c", Kind: pkg.Calls, Evidence: []pkg.Evidence{{Basis: "binding", Confidence: pkg.Exact}}}
	if err, ok := a.addRelation(r).(*pkg.BuildBudgetError); !ok || err.Resource != "MaxEvidence" || err.Used != 1 {
		t.Fatalf("evidence budget: %v", err)
	}
	a.opts.MaxEvidence = 3
	if err := a.addRelation(r); err != nil {
		t.Fatal(err)
	}
	if err, ok := a.locate("b", "c").(*pkg.BuildBudgetError); !ok || err.Resource != "MaxRelations" || err.Used != 2 {
		t.Fatalf("relation budget: %v", err)
	}
	if a.evidence != 2 || len(a.parents) != 1 || len(a.relations) != 1 {
		t.Fatal("failed or duplicate edges consumed capacity")
	}
}
