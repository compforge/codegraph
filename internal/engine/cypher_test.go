package engine

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=File reachability survives a change of callee that breaks the declaration chain.
// +link=component://docs/backend/query.md
func TestCypherLevelPaths(t *testing.T) {
	for _, callee := range []string{"Other", "Forward"} {
		t.Run(callee, func(t *testing.T) {
			docs := []Document{
				{Path: "a.go", Content: []byte("package demo\nfunc Entry(){" + callee + "()}\n")},
				{Path: "b.go", Content: []byte("package demo\nfunc Forward(){Save()}\nfunc Other(){}\n")},
				{Path: "c.go", Content: []byte("package demo\nfunc Save(){}\n")},
			}
			g, _, err := Analyze(t.Context(), "paths", docs, Options{})
			if err != nil {
				t.Fatal(err)
			}
			rows := query(t, g, `MATCH p=(a:Document)-[:depends_on*1..2]->(b:Document)
                WHERE a.path IN $paths AND b.path IN $paths RETURN p`, map[string]any{"paths": []string{"a.go", "c.go"}})
			if len(rows) != 1 {
				t.Fatalf("file paths: %v", rows)
			}
			p := rows[0]["p"].(pkg.Path)
			if len(p.Relations) != 2 || p.Nodes[1].Path != "b.go" {
				t.Fatalf("wrong file path: %+v", p)
			}
			calls := query(t, g, `MATCH p=(:Function {name:'Entry'})-[:calls*1..2]->(:Function {name:'Save'}) RETURN p`, nil)
			if callee == "Forward" && len(calls) != 1 || callee == "Other" && len(calls) != 0 {
				t.Fatalf("unexpected call chain: %v", calls)
			}
		})
	}
}

func TestCypherLevelBudgets(t *testing.T) {
	g, _, err := Analyze(t.Context(), "budget", documents(fixture(), "main.go", "helper.go", "lib/work.go"), Options{ModulePath: "example.org/demo", MaxResultRows: 1})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := g.Query(t.Context(), `MATCH (:Document)-[r:depends_on]->(:Document) RETURN r`, nil)
	if rows != nil || !errors.Is(err, ErrQueryBudget) {
		t.Fatalf("partial result: %v, %v", rows, err)
	}
}

// +case=Each ordered endpoint pair has one dependency with both original call sites.
func TestCypherDependencyProofs(t *testing.T) {
	g, _, err := Analyze(t.Context(), "proofs", documents(fixture(), "main.go", "lib/work.go"), Options{ModulePath: "example.org/demo"})
	if err != nil {
		t.Fatal(err)
	}
	calls := query(t, g, `MATCH (a:Function)-[r:calls]->(b:Function) WHERE a.path <> b.path RETURN r.id AS id ORDER BY r.id`, nil)
	if len(calls) != 2 {
		t.Fatal(calls)
	}
	for _, pattern := range []string{"(a:Document)-[r:depends_on]->(b:Document)", "(a:Directory)-[r:depends_on]->(b:Directory)"} {
		rows := query(t, g, "MATCH "+pattern+" RETURN r.sourceRelationIds AS ids", nil)
		if len(rows) != 1 || !reflect.DeepEqual(rows[0]["ids"], []any{calls[0]["id"], calls[1]["id"]}) {
			t.Fatalf("proofs for %s: %v", pattern, rows)
		}
	}
	if slices.ContainsFunc(g.Relations(), func(r pkg.Relation) bool { return r.Kind == pkg.DependsOn }) {
		t.Fatal("derived edges leaked into source facts")
	}
}

// +case=Queries can cross levels explicitly without classifying the membership edge as a directory hierarchy.
func TestCypherLevelKinds(t *testing.T) {
	docs := []Document{
		{Path: "src/file.go", Content: []byte("package demo\nfunc Entry(){Save()}\nfunc Save(){}\n")},
		{Path: "alias", Symlink: "src/file.go"},
		{Path: "alias-dir", Symlink: "src"},
		{Path: "module", Gitlink: gitlinkCommit},
	}
	g, _, err := Analyze(t.Context(), "kinds", docs, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for q, want := range map[string]string{
		`MATCH (a:Function {level:'symbol'})-[r:calls {level:'symbol'}]->(b:Function) RETURN b.levelKind AS k`:              "Function",
		`MATCH (a:Document {levelKind:'symlink'})-[r:links_to {level:'document'}]->(b:Document) RETURN b.levelKind AS k`:    "file",
		`MATCH (a:Directory {level:'directory'})-[r:located_in {level:'directory'}]->(b:Directory) RETURN b.levelKind AS k`: "Directory",
		`MATCH (a:Document {levelKind:'gitlink'})-[:located_in]->(b:Directory) RETURN b.levelKind AS k`:                     "Directory",
	} {
		rows := query(t, g, q, nil)
		if len(rows) != 1 || rows[0]["k"] != want {
			t.Fatalf("%s: %v", q, rows)
		}
	}
	if rows := query(t, g, `MATCH (:Document)-[r:links_to]->(:Directory) RETURN r`, nil); len(rows) != 1 {
		t.Fatal(rows)
	}
	if rows := query(t, g, `MATCH (:Document)-[r:links_to {level:'document'}]->(:Directory) RETURN r`, nil); len(rows) != 0 {
		t.Fatal(rows)
	}
	if rows := query(t, g, `MATCH (:Function)-[r:located_in {level:'symbol'}]->() RETURN r`, nil); len(rows) != 0 {
		t.Fatal(rows)
	}
	if rows := query(t, g, `MATCH (:Document)-[r:located_in {level:'directory'}]->() RETURN r`, nil); len(rows) != 0 {
		t.Fatal(rows)
	}
	if rows := query(t, g, `MATCH ()-[r:depends_on]->() RETURN r`, nil); len(rows) != 0 {
		t.Fatal(rows)
	}
}

func TestCypherDependencyRoundTrip(t *testing.T) {
	g, _, err := Analyze(t.Context(), "snapshot", documents(fixture(), "main.go", "lib/work.go"), Options{ModulePath: "example.org/demo"})
	if err != nil {
		t.Fatal(err)
	}
	const reverse = `MATCH p=(:Directory {path:$path})<-[d:depends_on]-(:Directory)
        WHERE 'calls' IN d.sourceKinds RETURN d, p, d.level AS level`
	params := map[string]any{"path": "lib"}
	rows := query(t, g, reverse, params)
	if len(rows) != 1 || rows[0]["level"] != "directory" {
		t.Fatal(rows)
	}
	edge := rows[0]["d"].(pkg.Relation)
	path := rows[0]["p"].(pkg.Path)
	if edge.Kind != pkg.DependsOn || edge.Target != path.Nodes[0].ID || edge.Source != path.Nodes[1].ID ||
		!reflect.DeepEqual(edge, path.Relations[0]) || len(edge.SourceRelationIDs) != 2 {
		t.Fatal(rows)
	}
	facts := query(t, g, `MATCH ()-[r]->() WHERE r.id IN $ids RETURN r ORDER BY r.id`, map[string]any{"ids": edge.SourceRelationIDs})
	if len(facts) != 2 {
		t.Fatal(facts)
	}
	for i, row := range facts {
		src := row["r"].(pkg.Relation)
		if src.ID != edge.SourceRelationIDs[i] || src.Kind != pkg.Calls || src.Location.Path != "main.go" || len(src.Evidence) == 0 {
			t.Fatal(src)
		}
	}
	edge.SourceRelationIDs[0] = "mutated"
	if path.Relations[0].SourceRelationIDs[0] == "mutated" {
		t.Fatal("path shares mutable evidence")
	}
	path.Relations[0].SourceRelationIDs[1] = "mutated"
	again := query(t, g, reverse, params)[0]["d"].(pkg.Relation)
	if again.ID != edge.ID || slices.Contains(again.SourceRelationIDs, "mutated") {
		t.Fatal(again)
	}
}

// +case=Several kinds may prove one dependency. Direct same-file facts stay on their original nodes.
func TestCypherMixedDependencyKinds(t *testing.T) {
	docs := []Document{
		{Path: "client.go", Content: []byte("package demo\nfunc Entry(v Value){Save(v)}\n")},
		{Path: "store.go", Content: []byte("package demo\ntype Value struct{}\nfunc Save(v Value){}\n")},
	}
	g, _, err := Analyze(t.Context(), "mixed", docs, Options{})
	if err != nil {
		t.Fatal(err)
	}
	rows := query(t, g, `MATCH (:Document)-[d:depends_on {level:'document'}]->(:Document)
        RETURN d.sourceKinds AS kinds, d AS edge`, nil)
	if len(rows) != 1 || !reflect.DeepEqual(rows[0]["kinds"], []any{"calls", "uses_type"}) {
		t.Fatal(rows)
	}
	edge := rows[0]["edge"].(pkg.Relation)
	if len(edge.SourceRelationIDs) != 2 || edge.Confidence != pkg.Exact {
		t.Fatal(edge)
	}
	if rows := query(t, g, `MATCH (:Directory)-[:depends_on]->(b:Directory) RETURN b`, nil); len(rows) != 0 {
		t.Fatal(rows)
	}
}

// +case=Bounded symbol paths count same-file calls and cannot switch to an unrelated declaration in an intermediate file.
func TestCypherCallDirections(t *testing.T) {
	docs := []Document{
		{Path: "a/a.go", Content: []byte("package a\nimport \"example.org/m/b\"\nimport \"example.org/m/d\"\nfunc A(){ forward() }\nfunc forward(){ b.B() }\nfunc Other(){ d.D() }")},
		{Path: "b/b.go", Content: []byte("package b\nimport \"example.org/m/c\"\nimport \"example.org/m/d\"\nfunc B(){ c.C() }\nfunc Other(){ d.D() }")},
		{Path: "c/c.go", Content: []byte("package c\nfunc C(){}")},
		{Path: "d/d.go", Content: []byte("package d\nfunc D(){}")},
	}
	g, _, err := Analyze(t.Context(), "impact", docs, Options{ModulePath: "example.org/m"})
	if err != nil {
		t.Fatal(err)
	}

	a := g.Find("a/a.go", pkg.Function, "A")[0].ID
	c := g.Find("c/c.go", pkg.Function, "C")[0].ID
	rows := query(t, g, `MATCH p=(start {id:$id})-[:calls*1..3]->(target) RETURN target.id AS target, p`, map[string]any{"id": a})
	if len(rows) != 3 {
		t.Fatal(rows)
	}
	for _, row := range rows {
		p := row["p"].(pkg.Path)
		if p.Nodes[len(p.Nodes)-1].Path == "d/d.go" || (row["target"] == c) != (len(p.Relations) == 3) {
			t.Fatal(p)
		}
		for i, r := range p.Relations {
			if r.Kind != pkg.Calls || r.Source != p.Nodes[i].ID || r.Target != p.Nodes[i+1].ID || len(r.Evidence) == 0 {
				t.Fatal(r)
			}
		}
	}
	callers := query(t, g, `MATCH p=(caller)-[:calls*1..2]->(target {id:$id})
        WHERE caller.level = 'symbol' RETURN caller.path AS path, p`, map[string]any{"id": c})
	if len(callers) != 2 {
		t.Fatal(callers)
	}
	for _, row := range callers {
		path := row["p"].(pkg.Path)
		if row["path"] == "a/a.go" && (len(path.Relations) != 2 || path.Nodes[0].Name != "forward") {
			t.Fatal(path)
		}
	}
}

func TestCypherHierarchyAndAdmission(t *testing.T) {
	docs := []Document{
		{Path: "app.go", Content: []byte(`package app; import "example.org/lib"; type Child interface{lib.Base}`)},
		{Path: "lib/base.go", Content: []byte(`package lib;type Base interface{Run()}`)},
	}
	g, _, err := Analyze(t.Context(), "rev", docs, Options{ModulePath: "example.org", Admission: AnalysisAdmission()})
	if err != nil {
		t.Fatal(err)
	}

	symbols := query(t, g, `MATCH ()-[r:extends {level:'symbol'}]->() RETURN r`, nil)
	files := query(t, g, `MATCH (:Document)-[r:depends_on]->(:Document) WHERE 'extends' IN r.sourceKinds RETURN r`, nil)
	if len(symbols) != 1 || len(files) != 1 || !slices.Contains(files[0]["r"].(pkg.Relation).SourceRelationIDs, symbols[0]["r"].(pkg.Relation).ID) {
		t.Fatal(symbols, files)
	}
	limited := built(t, Options{Admission: &AdmissionPolicy{NodeKinds: []pkg.NodeKind{pkg.DocumentNodeKind, pkg.Function}}})
	if rows := query(t, limited, `MATCH (n:Directory) RETURN n`, nil); len(rows) != 0 {
		t.Fatalf("invented directory: %v", rows)
	}
}

func TestCypherRecursionAndBudget(t *testing.T) {
	g := built(t, Options{})
	rows := query(t, g, `MATCH (a:Function)-[r:calls]->(b:Function) WHERE a.id = b.id RETURN r`, nil)
	if len(rows) != 1 {
		t.Fatal(rows)
	}
	tiny := built(t, Options{MaxResultBytes: 1})
	if rows, err := tiny.Query(t.Context(), `MATCH (:Directory)-[r:depends_on]->(:Directory) RETURN r`, nil); rows != nil || !errors.Is(err, ErrQueryBudget) {
		t.Fatal(rows, err)
	}
}

// +case=Self calls keep both occurrences at the symbol level. A top-level
// call into the same declaration has a document source and no symbol level.
// +link=component://docs/backend/graph.md#直接关系如何形成
func TestSymbolRelationEndpoints(t *testing.T) {
	docs := []Document{{Path: "app.ts", Content: []byte("function run() { run(); run() }\nrun()")}}
	g, _, err := Analyze(t.Context(), "recursive", docs, Options{Level: analysis.O2})
	if err != nil {
		t.Fatal(err)
	}
	all := query(t, g, "MATCH ()-[r:calls]->() RETURN r", nil)
	symbols := query(t, g, "MATCH ()-[r:calls {level:'symbol'}]->() RETURN r", nil)
	if len(all) != 3 || len(symbols) != 2 {
		t.Fatalf("all=%v symbols=%v", all, symbols)
	}
	a, b := symbols[0]["r"].(pkg.Relation), symbols[1]["r"].(pkg.Relation)
	if a.ID == b.ID || a.Source != a.Target || b.Source != b.Target || a.Source != b.Source {
		t.Fatal(symbols)
	}
	if len(g.DocumentDependencies()) != 0 || len(g.DirectoryDependencies()) != 0 {
		t.Fatal("recursive calls crossed a material boundary")
	}
}
