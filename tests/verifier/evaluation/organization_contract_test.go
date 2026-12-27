package evaluation_test

import (
	"context"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/tests/verifier/oracle"
)

func TestOrganizationAndOccurrenceOracleRejectsLoss(t *testing.T) {
	root := fixtureRoot(t, map[string]string{
		"p.go":     "package corpus; import \"example.org/corpus/lib\"; type Pair struct{A,B int};func Entry(){lib.Target();lib.Target()}",
		"lib/a.go": "package lib;func Target(){}",
		"lib/b.go": "package lib;type Box struct{};func(Box) Run(){}",
	})
	o, docs, _, err := oracle.LoadGo(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	a, err := observe(context.Background(), o.Module, "organization", docs)
	if err != nil {
		t.Fatal(err)
	}
	e := evaluate(o, a)
	for _, key := range []string{"organization_structure/in_namespace", "organization_structure/contains", "organizations/Module", "organizations/Package", "relation_occurrences/declares", "relation_occurrences/in_namespace", "relation_occurrences/contains", "relation_occurrences/imports", "relation_occurrences/calls", "relation_occurrences/references"} {
		m := e.Measurements[key]
		if m == nil || m.Expected == 0 || m.Found != m.Expected || m.Unexpected != 0 {
			t.Fatalf("%s: %+v findings=%v", key, m, e.Findings)
		}
	}

	for _, kind := range []cg.RelationKind{cg.InNamespace, cg.Contains} {
		for _, mutation := range []string{"delete", "wrong-parent", "duplicate"} {
			t.Run(string(kind)+"/"+mutation, func(t *testing.T) {
				changed := a
				changed.Relations = append([]cg.Relation(nil), a.Relations...)
				namespaces := map[string]bool{}
				for _, n := range a.Nodes {
					namespaces[n.ID] = n.Kind == cg.Module || n.Kind == cg.Package
				}
				index := -1
				for i, r := range a.Relations {
					if r.Kind == kind && namespaces[r.Target] && (kind == cg.InNamespace || namespaces[r.Source]) {
						index = i
						break
					}
				}
				if index < 0 {
					t.Fatal("fixture lacks organization edge")
				}
				switch mutation {
				case "delete":
					changed.Relations = append(changed.Relations[:index], changed.Relations[index+1:]...)
				case "wrong-parent":
					changed.Relations[index].Target = changed.Relations[index].Source
				case "duplicate":
					changed.Relations = append(changed.Relations, changed.Relations[index])
				}
				key := "organization_structure/" + string(kind)
				before, after := e.Measurements[key], evaluate(o, changed).Measurements[key]
				if before.Expected != after.Expected {
					t.Fatal("mutation changed denominator")
				}
				if mutation == "duplicate" {
					if after.Found != before.Found || after.Unexpected != 1 {
						t.Fatal(after)
					}
				} else if after.Found != before.Found-1 || (mutation == "wrong-parent" && after.Unexpected != 1) {
					t.Fatal(after)
				}
			})
		}
	}
	// Removing a call also loses its callee binding in the identifier metric;
	// another occurrence between the same declarations cannot satisfy either.
	changed := a
	changed.Relations = append([]cg.Relation(nil), a.Relations...)
	for i, r := range changed.Relations {
		if r.Kind == cg.Calls {
			changed.Relations = append(changed.Relations[:i], changed.Relations[i+1:]...)
			break
		}
	}
	bad := evaluate(o, changed)
	if bad.Measurements["relation_occurrences/calls"].Found != 1 || bad.Measurements["relation_occurrences/calls"].Expected != 2 || bad.Measurements["relation_occurrences/references"].Found != e.Measurements["relation_occurrences/references"].Found-1 {
		t.Fatal(bad.Measurements)
	}
	changed = a
	changed.Nodes = append([]cg.Node(nil), a.Nodes...)
	for i, n := range changed.Nodes {
		if n.Kind == cg.Package {
			changed.Nodes[i].QualifiedName = "wrong"
			break
		}
	}
	if m := evaluate(o, changed).Measurements["organizations/Package"]; m.Found != 1 || m.Unexpected != 1 {
		t.Fatal(m)
	}
	// Duplicate IDs must not hide a duplicate declaration-level call occurrence.
	changed = a
	changed.Relations = append([]cg.Relation(nil), a.Relations...)
	for _, r := range a.Relations {
		if r.Kind == cg.Calls {
			changed.Relations = append(changed.Relations, r)
			break
		}
	}
	bad = evaluate(o, changed)
	if bad.Measurements["relation_occurrences/calls"].Unexpected != 1 {
		t.Fatal(bad.Measurements)
	}
}

func TestFlatModulesDoNotInventNamespaceParents(t *testing.T) {
	o := &oracle.Snapshot{Organizations: map[string]oracle.Organization{
		"a": {Kind: cg.Module, Name: "a", QualifiedName: "a"},
		"b": {Kind: cg.Module, Name: "b", QualifiedName: "b"},
	}}
	a := observed{Nodes: []cg.Node{{ID: "a", Kind: cg.Module, Name: "a", QualifiedName: "a"}, {ID: "b", Kind: cg.Module, Name: "b", QualifiedName: "b"}}, Relations: []cg.Relation{{Source: "a", Target: "b", Kind: cg.Contains}}}
	e := evaluate(o, a)
	m := e.Measurements["organization_structure/contains"]
	if m == nil || m.Expected != 0 || m.Unexpected != 1 {
		t.Fatalf("fabricated directory nesting was accepted: %+v", m)
	}
}

// Directory nodes have no source Location, but are not language organizations.
// Their presence must not hide a fabricated semantic membership edge either.
func TestDirectoryIsOutsideLanguageOrganizationOracle(t *testing.T) {
	o := &oracle.Snapshot{Organizations: map[string]oracle.Organization{
		"m": {Kind: cg.Module, Name: "m", QualifiedName: "m"},
	}}
	a := observed{Nodes: []cg.Node{
		{ID: "m", Kind: cg.Module, Name: "m", QualifiedName: "m"},
		{ID: "dir", Kind: cg.DirectoryNodeKind, Path: "src"},
		{ID: "root", Kind: cg.DirectoryNodeKind, Path: "."},
	}, Relations: []cg.Relation{{Source: "dir", Target: "root", Kind: cg.InDirectory}}}
	e := evaluate(o, a)
	if e.Measurements["organizations/Directory"] != nil || len(e.Findings) != 0 {
		t.Fatal("directory counted as language organization", e)
	}
	if m := e.Measurements["organizations/Module"]; m == nil || m.Expected != 1 || m.Found != 1 || m.Unexpected != 0 {
		t.Fatal(m)
	}
	a.Relations = append(a.Relations, cg.Relation{Source: "m", Target: "dir", Kind: cg.Contains})
	if m := evaluate(o, a).Measurements["relation_occurrences/contains"]; m == nil || m.Unexpected != 1 {
		t.Fatal("fabricated semantic membership escaped the oracle", m)
	}
}
