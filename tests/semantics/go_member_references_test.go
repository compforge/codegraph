package semantics_test

import (
	"context"
	"strings"
	"testing"

	"github.com/compforge/codegraph"
)

func TestGoMemberReferenceReceivers(t *testing.T) {
	for _, tc := range []struct{ name, setup, expr, target string }{
		{"parameter", "", "box.Value", "Box.Value"},
		{"method-value", "", "box.Work", "Box.Work"},
		{"method-expression", "", "Box.Work", "Box.Work"},
		{"dereference", "", "(*box).Value", "Box.Value"},
		{"literal", "", "(Box{}).Value", "Box.Value"},
		{"new", "", "new(Box).Value", "Box.Value"},
		{"initialized", "local := &Box{};", "local.Value", "Box.Value"},
		{"alias-value", "local := box;", "local.Work", "Box.Work"},
		{"pointer-alias", "type Alias = *Box; var local Alias;", "local.Work", "Box.Work"},
		{"defined-pointer", "type Pointer *Box; var local Pointer;", "local.Value", "Box.Value"},
		{"alias-type", "type Alias = Box; var local Alias;", "local.Work", "Box.Work"},
		{"defined-type-field", "type Named Box; var local Named;", "local.Value", "Box.Value"},
		{"defined-type-method", "type Named Box; var local Named;", "local.Work", ""},
		{"shadow", "type Box struct{ Value int }; var local Box;", "local.Value", "Entry.Box.Value"},
		{"outer-type-identity", "local := box; type Box struct{ Wrong int };", "local.Value", "Box.Value"},
		{"generic", "local := Generic[int]{};", "local.Value", "Generic.Value"},
		{"interface", "var local Interface;", "local.Work", "Interface.Work"},
		{"defined-interface", "type Named Interface; var local Named;", "local.Work", "Interface.Work"},
		{"embedded-interface", "var local Combined;", "local.Work", "Interface.Work"},
		{"declared-return", "", "Make().Value", "Box.Value"},
		{"member-chain", "", "box.Child.Value", "Box.Value"},
		{"unknown-parameter", "", "unknown.Value", ""},
		{"builtin-spelling", "", "box.close", "Box.close"},
		{"deduplicate", "local := Box{}; local = Box{};", "local.Value", "Box.Value"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := `package app
 const Value=1
 func Work(){}
 type Box struct{ Value int; Child *Box; close func() }
 func (b Box) Work(){}
 type Generic[T any] struct { Value T }
 type Interface interface{ Work() }
 type Combined interface{ Interface }
 func Make() Box{return Box{}}
 func Entry(box *Box, unknown any){ ` + tc.setup + ` _ = ` + tc.expr + ` }
 `
			g, _, err := codegraph.Build(context.Background(), "members", []codegraph.Document{{Path: "app.go", Content: []byte(source)}}, codegraph.Options{})
			if err != nil {
				t.Fatal(err)
			}
			selectorStart := strings.LastIndex(source, tc.expr) + strings.LastIndex(tc.expr, ".") + 1
			rows := query(t, g, `MATCH (source)-[r:reads]->(target) WHERE source.kind <> 'Reference' RETURN r,target`, nil)
			count := 0
			for _, row := range rows {
				edge, target := row["r"].(codegraph.Relation), row["target"].(codegraph.Node)
				if edge.Location.StartByte != selectorStart {
					continue
				}
				count++
				if target.QualifiedName != tc.target || edge.Confidence != codegraph.Constrained || edge.Evidence[0].Basis != "receiver_type" {
					t.Fatalf("unexpected member binding: %+v", row)
				}
			}
			if tc.target != "" {
				if count != 1 {
					t.Fatalf("member edges=%d, report=%+v", count, g.Report())
				}
			} else {
				if count != 0 {
					t.Fatal(rows)
				}
				localized := false
				for _, gap := range g.Report().Diagnostics {
					if gap.Code == "unresolved_reference" && gap.Location.StartByte == selectorStart {
						localized = true
					}
				}
				if !localized {
					t.Fatalf("missing member must retain a local diagnostic: %+v", g.Report())
				}
			}
		})
	}
}

func TestGoMemberReferencesImportedReload(t *testing.T) {
	ctx := context.Background()
	source := `package app
 import alias "example.org/types"
 func Entry(box *alias.Box){ _ = box.Value; _ = box.Work; _ = (*alias.Box).Work; _ = alias.Box.Work }
 `
	g, _, err := buildTestBuilder(ctx, "member-reload", []codegraph.Document{{Path: "app.go", Content: []byte(source)}}, codegraph.Options{ModulePath: "example.org"})
	if err != nil {
		t.Fatal(err)
	}
	check := func(want int) {
		t.Helper()
		count := 0
		for _, row := range query(t, g.Result(), `MATCH (source)-[r:reads]->(target) WHERE source.kind <> 'Reference' RETURN r,target`, nil) {
			e, n := row["r"].(codegraph.Relation), row["target"].(codegraph.Node)
			if e.Location.Path == "app.go" && (n.Kind == codegraph.Field || n.Kind == codegraph.Method) {
				count++
				if e.Location.StartByte == strings.LastIndex(source, "Work") || e.Confidence != codegraph.Constrained || !strings.HasPrefix(n.Location.Path, "types/") {
					t.Fatal(row)
				}
			}
		}
		if count != want {
			t.Fatalf("member edges=%d want=%d", count, want)
		}
	}
	check(0)
	err = g.AddDocuments(ctx, codegraph.Document{Path: "types/types.go", Content: []byte("package model; type Box struct { Value int }")}, codegraph.Document{Path: "types/methods.go", Content: []byte("package model; func (b *Box) Work(){}")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = g.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	check(3)
}

func TestGoMemberReferencesScopeAndAmbiguity(t *testing.T) {
	docs := []codegraph.Document{
		{Path: "use.go", Content: []byte("package app; func Entry(box *Box){ _ = box.Value }")},
		{Path: "a.go", Content: []byte("package app; type Box struct{ Value int }")},
		{Path: "b.go", Content: []byte("package app; type Box struct{ Value string }")},
		{Path: "other/box.go", Content: []byte("package other; type Box struct{ Value int }")},
		{Path: "extra_test.go", Content: []byte("package app; type Box struct{ Value int }")},
	}
	g, _, err := codegraph.Build(context.Background(), "ambiguous-members", docs, codegraph.Options{})
	if err != nil {
		t.Fatal(err)
	}
	rows := query(t, g, `MATCH (:Function {name:'Entry'})-[r:reads]->(target:Field) RETURN r,target`, nil)
	if len(rows) != 2 {
		t.Fatal(rows)
	}
	for _, row := range rows {
		e, n := row["r"].(codegraph.Relation), row["target"].(codegraph.Node)
		if e.Confidence != codegraph.Constrained || (n.Location.Path != "a.go" && n.Location.Path != "b.go") {
			t.Fatal(row)
		}
	}
	limited, err := codegraph.NewBuilder("member-budget", codegraph.Options{MaxRelations: len(g.Relations()) - 1})
	if err != nil {
		t.Fatal(err)
	}
	if err = limited.AddDocuments(context.Background(), docs...); err != nil {
		t.Fatal(err)
	}
	if _, err = limited.Wait(context.Background()); err == nil || len(limited.Result().Nodes()) != 0 {
		t.Fatalf("member relations must respect atomic budget: %v", err)
	}
}

// +case=Only a unique shortest embedding path binds a selector, even when two paths lead to the same declaration.
// +link=component://docs/languages.md
func TestGoPromotedFieldSelection(t *testing.T) {
	for _, tc := range []struct{ name, fields, target string }{
		{"pointer", "*Base", "Base.Value"},
		{"direct", "Base; Value int", "Box.Value"},
		{"shallow", "Deep; Other", "Other.Value"},
		{"tie", "Base; Other", ""},
		{"diamond", "Left; Right", ""},
		{"aliases", "Base; Alias", ""},
		{"method-tie", "Base; WithMethod", ""},
		{"recursive", "*Box; Left", "Base.Value"},
		{"named", "Child Base", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := `package app
type Base struct { Value int }
type Alias = Base
type Other struct { Value int }
type Left struct { Base }
type Right struct { *Base }
type Deep struct { Left }
type WithMethod struct {}
func (WithMethod) Value() {}
type Box struct { ` + tc.fields + ` }
func Entry(b Box) { _ = b.Value }
`
			g, _, err := codegraph.Build(context.Background(), "embedding", []codegraph.Document{{Path: "app.go", Content: []byte(source)}}, codegraph.Options{})
			if err != nil {
				t.Fatal(err)
			}
			rows := query(t, g, `MATCH (:Function {name:'Entry'})-[r:reads]->(target) RETURN r,target`, nil)
			if tc.target == "" {
				if len(rows) != 0 {
					t.Fatal(rows)
				}
				for _, d := range g.Report().Diagnostics {
					if d.Code == "unresolved_reference" && d.Location.StartByte == strings.LastIndex(source, "Value") {
						return
					}
				}
				t.Fatal("missing selector diagnostic", g.Report())
			}
			if len(rows) != 1 || rows[0]["target"].(codegraph.Node).QualifiedName != tc.target {
				t.Fatal(rows, g.Report())
			}
		})
	}
}

// +case=A type switch narrows only the guard binding in a single non-nil case. Promoted fields retain their defining package and type.
func TestGoTypeSwitchPromotedFields(t *testing.T) {
	source := `package app
import m "example.org/model"
func Entry(x any) {
	switch v := x.(type) {
	case *m.Alias:
		alias := v
		alias.Child.Value = 1
		_ = v.private
		{ v := m.Other{}; _ = v.Child }
		_ = v.Child
	case m.Other:
		_ = v.Child
	case m.Box, m.Third:
		_ = v.Child
	case nil:
		_ = v.Child
	default:
		_ = v.Child
	}
	_ = m.Box{Child: 0}
}
`
	g, _, err := codegraph.Build(context.Background(), "switch", []codegraph.Document{
		{Path: "app.go", Content: []byte(source)},
		{Path: "model/base.go", Content: []byte("package model; type hidden struct { Child Leaf; private int }; type Leaf struct { Value int }")},
		{Path: "model/types.go", Content: []byte("package model; type Box struct { *hidden }; type Alias = Box; type Other struct { Child int }; type Third struct { Child int }")},
	}, codegraph.Options{ModulePath: "example.org"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]map[int]string{
		"reads":  {7: "hidden.Child", 9: "Other.Child", 10: "hidden.Child", 12: "Other.Child"},
		"writes": {7: "Leaf.Value"},
	}
	for kind, lines := range want {
		for _, row := range query(t, g, `MATCH (:Function {name:'Entry'})-[r:`+kind+`]->(target:Field) RETURN r,target`, nil) {
			e, n := row["r"].(codegraph.Relation), row["target"].(codegraph.Node)
			if lines[e.Location.Line] != n.QualifiedName || e.Confidence != codegraph.Constrained {
				t.Errorf("unexpected %s at line %d to %s", kind, e.Location.Line, n.QualifiedName)
			}
			delete(lines, e.Location.Line)
		}
		if len(lines) != 0 {
			t.Errorf("missing %s at %v", kind, lines)
		}
	}
}
