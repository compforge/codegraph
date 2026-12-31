package golang

import (
	"testing"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +case=Direct aliases need no Go syntax or SDK selection to locate a
// field. A defined pointer still excludes methods across the alias hop.
// +link=component://docs/frontend/go.md#go-成员选择
func TestAliasMemberWithoutTypeShape(t *testing.T) {
	f := Facts{Path: "model.go", Declarations: []Declaration{
		{Name: "Owner", Kind: "type_alias"}, {Name: "User", Kind: "struct"},
		{Name: "ID", Kind: "field"}, {Name: "Save", Kind: "method"},
	}}
	g := ir.NewGraph(ir.NewAnalysisScope(map[string]Facts{f.Path: f}), ir.Limits{})
	owner, user := ir.DeclarationRef(f.Path, 0), ir.DeclarationRef(f.Path, 1)
	field, method := ir.DeclarationRef(f.Path, 2), ir.DeclarationRef(f.Path, 3)
	for _, node := range []ir.Node{
		{Node: owner.Node(), NodeKind: pkg.TypeAlias}, {Node: user.Node(), NodeKind: pkg.Struct},
		{Node: field.Node(), Name: "ID", NodeKind: pkg.Field}, {Node: method.Node(), Name: "Save", NodeKind: pkg.Method},
	} {
		g.Index.RegisterNode(node)
	}
	g.Index.AddEvidence(ir.EdgeKey{Source: owner, Target: user, Kind: pkg.Aliases}, ir.Evidence{Confidence: ir.Exact})
	for _, member := range []Ref{field, method} {
		g.Index.AddEvidence(ir.EdgeKey{Source: user, Target: member, Kind: pkg.Contains}, ir.Evidence{Confidence: ir.Exact})
	}
	if err := g.IndexHierarchy(t.Context()); err != nil {
		t.Fatal(err)
	}
	c := checker{index: &packageIndex{Index: g.Index}}
	s := goSelector{use: &f, methods: c.methodsFor(g), files: g.Scope.Files, limit: 1}
	root := goSelection{Ref: owner, addressable: true, fieldsOnly: true}
	s.name = "ID"
	got, err := s.selectMember(t.Context(), root)
	if err != nil || len(got) != 1 || got[0].Ref != field || !got[0].addressable {
		t.Fatalf("field selection: %v, %v", got, err)
	}
	s.name = "Save"
	if got, err := s.selectMember(t.Context(), root); err != nil || len(got) != 0 {
		t.Fatalf("field-only selection: %v, %v", got, err)
	}
	root.fieldsOnly = false
	if got, err := s.selectMember(t.Context(), root); err != nil || len(got) != 1 || got[0].Ref != method || got[0].inherited {
		t.Fatalf("method selection: %v, %v", got, err)
	}
}
