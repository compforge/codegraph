package emission

import (
	"testing"

	"github.com/compforge/codegraph/internal/compiler/ir"
	"github.com/compforge/codegraph/pkg"
)

// +case:id=internal_kind_publication,expect=`Open enums allow internal extensions but the publication boundary rejects them`
func TestInternalKindsCannotPublish(t *testing.T) {
	a := &emitter{nodes: map[string]pkg.Node{}, relations: map[string]pkg.Relation{}}
	if err := a.addNode(pkg.Node{Kind: pkg.NodeKind("binding_candidate")}); err == nil {
		t.Fatal("internal node accepted")
	}
	if err := a.addRelation(pkg.Relation{Kind: ir.NameUse}); err == nil {
		t.Fatal("internal relation accepted")
	}
}

// +case=Semantic gaps preserve their source location and expose only public relations.
func TestGapDiagnostic(t *testing.T) {
	f := ir.Facts{Path: "a", LineStarts: []int{0, 4}}
	for _, tc := range []struct{ input, want pkg.RelationKind }{
		{ir.CallTargetUse, pkg.Calls},
		{ir.NameUse, pkg.Reads},
		{ir.CompositeKeyUse, pkg.Reads},
		{ir.ReadWriteUse, pkg.Writes},
		{pkg.UsesType, pkg.UsesType},
		{"internal_candidate", ""},
	} {
		d := GapDiagnostic(f, ir.Gap{Path: f.Path, Relation: string(tc.input), Span: ir.Span{Start: 5, End: 6}})
		if d.Relation != tc.want || d.Location.Path != "a" || d.Location.Line != 2 || d.Location.Column != 2 {
			t.Errorf("gap %q: got %+v", tc.input, d)
		}
	}
}
