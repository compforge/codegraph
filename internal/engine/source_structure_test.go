package engine

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/backend/graph"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=File outlines are derived from graph declarations and lexical edges, without reading source or parser outlines again.
func TestGraphSourceStructure(t *testing.T) {
	cases := []struct{ path, source, outline string }{
		{"box.go", "package p\r\n// 文档\r\ntype Box struct { A, B int; *Other }\r\ntype Other struct{}\r\ntype API interface { Run() }\r\nfunc (b Box) Run() {}\r\nfunc Outer() { type Inner struct { Value int }; _ = Inner{} }\r\n",
			"Struct Box\n  Field A\n  Field B\n  Field Other\nStruct Other\nInterface API\n  Method Run\nMethod Run\nFunction Outer\n  Struct Inner\n    Field Value\n"},
		{"box.py", "@decorate\nclass Box:\n    async def run(self):\n        def nested(): pass\n        return nested()\ndef outside(): pass\n",
			"Class Box\n  Method run\n    Function nested\nFunction outside\n"},
		{"box.ts", "export class Box { run() { function nested() {} } }\nfunction first() {} function second() {}\n",
			"Class Box\n  Method run\n    Function nested\nFunction first\nFunction second\n"},
	}
	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			facts := extractTestFacts(t, newTestExtractor(t, nil), tc.path, tc.source)
			builder, err := NewBatch("structure", Options{})
			if err != nil {
				t.Fatal(err)
			}
			if err = builder.Add(facts); err != nil {
				t.Fatal(err)
			}
			g, _, err := builder.Analyze(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if got := graphOutline(t, g, tc.path); got != tc.outline {
				t.Fatalf("outline =\n%s\nwant\n%s", got, tc.outline)
			}
			for _, d := range facts.Declarations {
				nodes := g.Find(tc.path, d.Kind, d.QualifiedName)
				if len(nodes) != 1 || !reflect.DeepEqual(nodes[0].NameLocation, d.NameLocation) {
					t.Fatalf("name location changed for %s: %+v", d.QualifiedName, nodes)
				}
				n := nodes[0]
				if n.NameLocation == nil {
					t.Fatalf("missing name location: %+v", n)
				}
				loc := *n.NameLocation
				if loc.StartByte < n.Location.StartByte || loc.EndByte > n.Location.EndByte || loc.StartByte >= loc.EndByte {
					t.Fatalf("name lies outside declaration: %+v", n)
				}
				// These fixtures use untransformed identifier captures.
				assertDocumentationLocation(t, tc.path, tc.source, pkg.Documentation{Text: n.Name, Location: loc})
				parents := g.RelationsTo(n.ID, pkg.Encloses)
				if len(parents) != 1 || parents[0].Confidence != pkg.Exact || parents[0].Location != *n.Location {
					t.Fatalf("declaration must have one lexical parent: %+v", parents)
				}
			}
			rows := query(t, g, `MATCH (:Document {path:$path})-[:declares]->(n) WHERE n.nameStartByte IS NOT NULL RETURN n, n.nameStartByte AS nameStart, n.nameEndByte AS nameEnd, n.nameLine AS line, n.nameColumn AS column, n.nameEndLine AS endLine, n.nameEndColumn AS endColumn, n.endLine AS declarationEndLine ORDER BY n.startByte`, map[string]any{"path": tc.path})
			if len(rows) != len(facts.Declarations) {
				t.Fatalf("missing Cypher names: %+v", rows)
			}
			for _, row := range rows {
				n := row["n"].(pkg.Node)
				loc := n.NameLocation
				for key, want := range map[string]int{"nameStart": loc.StartByte, "nameEnd": loc.EndByte, "line": loc.Line, "column": loc.Column, "endLine": loc.EndLine, "endColumn": loc.EndColumn, "declarationEndLine": n.Location.EndLine} {
					if row[key] != int64(want) {
						t.Fatalf("%s = %v, want %d", key, row[key], want)
					}
				}
			}
		})
	}
}

// This renderer intentionally knows only the public Graph contract. It also
// checks the equivalent Cypher view, so a second stored Outline cannot mask
// information missing from the graph.
func graphOutline(t *testing.T, g *graph.Graph, path string) string {
	t.Helper()
	var out strings.Builder
	seen := map[string]bool{}
	var visit func(string, int)
	visit = func(parent string, depth int) {
		edges := g.RelationsFrom(parent, pkg.Encloses)
		rows := query(t, g, `MATCH (p {id:$parent})-[:encloses]->(c) RETURN c ORDER BY c.startByte`, map[string]any{"parent": parent})
		if len(edges) != len(rows) {
			t.Fatal("Cypher lost lexical children")
		}
		for i, edge := range edges {
			if seen[edge.Target] {
				t.Fatal("duplicate or cyclic lexical edge", edge)
			}
			seen[edge.Target] = true
			n, ok := g.Node(edge.Target)
			if !ok || n.Location == nil || n.Location.Path != path {
				t.Fatal("lexical edge leaves document", edge)
			}
			if !reflect.DeepEqual(n, rows[i]["c"]) {
				t.Fatal("Cypher outline differs", rows)
			}
			fmt.Fprintf(&out, "%s%s %s\n", strings.Repeat("  ", depth), n.Kind, n.Name)
			visit(n.ID, depth+1)
		}
	}
	visit(graph.DocumentID(path), 0)
	if len(seen) != len(g.Find(path, "", "")) {
		t.Fatal("outline omitted a declaration")
	}
	return out.String()
}

// +case=Binding a receiver in another file enriches semantic membership without changing either file's lexical structure.
func TestSourceStructureIndependentOfBinding(t *testing.T) {
	ctx := context.Background()
	method := Document{Path: "methods.go", Content: []byte("package p\nfunc (b Box) Run() {}\n")}
	b, _ := NewBatch("same-snapshot", Options{})
	f := extractTestFacts(t, newTestExtractor(t, nil), method.Path, string(method.Content))
	if err := b.Add(f); err != nil {
		t.Fatal(err)
	}
	before, _, err := b.Analyze(ctx)
	if err != nil {
		t.Fatal(err)
	}
	original := before.Find(method.Path, pkg.Method, "Box.Run")[0]
	if len(before.RelationsTo(original.ID, pkg.Contains)) != 0 {
		t.Fatal("unresolved receiver was invented")
	}
	typ := extractTestFacts(t, newTestExtractor(t, nil), "types.go", "package p\ntype Box struct{}\n")
	if err := b.Add(typ); err != nil {
		t.Fatal(err)
	}
	after, _, err := b.Analyze(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := graphOutline(t, after, method.Path); got != graphOutline(t, before, method.Path) {
		t.Fatal("binding changed lexical outline", got)
	}
	if !reflect.DeepEqual(before.RelationsTo(original.ID, pkg.Encloses), after.RelationsTo(original.ID, pkg.Encloses)) {
		t.Fatal("binding reparented lexical declaration")
	}
	owners := after.RelationsTo(original.ID, pkg.Contains)
	if len(owners) != 1 {
		t.Fatal("receiver ownership missing", owners)
	}
	owner, _ := after.Node(owners[0].Source)
	if owner.Name != "Box" || owner.Location.Path != "types.go" {
		t.Fatal("wrong semantic owner", owner)
	}
	if graphOutline(t, after, "types.go") != "Struct Box\n" {
		t.Fatal("method leaked into receiver file outline")
	}
	// Mutating an extraction view or a returned node must not move graph names.
	f.Declarations[0].NameLocation.StartByte = 0
	fresh, _ := f.View()
	if fresh.Declarations[0].NameLocation.StartByte == 0 {
		t.Fatal("Facts alias name location")
	}
	n := after.Find(method.Path, pkg.Method, "Box.Run")[0]
	n.NameLocation.StartByte = 0
	reloaded, _ := after.Node(original.ID)
	if reloaded.NameLocation.StartByte == 0 {
		t.Fatal("Find aliases graph name location")
	}
	rows := query(t, after, `MATCH (n:Method) RETURN n`, nil)
	rows[0]["n"].(pkg.Node).NameLocation.Path = "corrupt"
	if n, _ := after.Node(original.ID); n.NameLocation.Path != method.Path {
		t.Fatal("Query aliases graph name location")
	}
}

// +case=Cached extraction feeds graph production once; every outline view reads only published nodes and relations.
func TestGraphOutlineFromCachedProduction(t *testing.T) {
	ctx := context.Background()
	cache := extractionCache(t, 4, 4096)
	e := newTestExtractor(t, cache)
	parsed := 0
	parseObserver = func(string) { parsed++ }
	defer func() { parseObserver = nil }()
	doc := Document{Path: "box.ts", Content: []byte("export class Box { run() {} }\n")}
	facts, err := e.Extract(ctx, doc)
	if err != nil {
		t.Fatal(err)
	}
	first := buildTestFacts(t, "first", Options{}, facts)
	again, err := e.Submit(ctx, doc).Wait()
	if err != nil {
		t.Fatal(err)
	}
	second := buildTestFacts(t, "second", Options{}, again)
	if parsed != 1 {
		t.Fatalf("parsed %d times, want one", parsed)
	}
	want := "Class Box\n  Method run\n"
	if graphOutline(t, first, doc.Path) != want || graphOutline(t, second, doc.Path) != want {
		t.Fatal("cached production changed graph structure")
	}
	doc.Content = []byte("export function changed() {}\n")
	changed, err := e.Extract(ctx, doc)
	if err != nil {
		t.Fatal(err)
	}
	third := buildTestFacts(t, "third", Options{}, changed)
	if parsed != 2 || graphOutline(t, third, doc.Path) != "Function changed\n" {
		t.Fatal("changed content reused stale structure")
	}
	if graphOutline(t, first, doc.Path) != want {
		t.Fatal("later production changed a published outline")
	}
}

// +case=Consumers distinguish an empty file outline from unavailable analysis using the published coverage report.
func TestGraphOutlineCoverage(t *testing.T) {
	for _, tc := range []struct {
		doc        Document
		diagnostic string
	}{
		{Document{Path: "empty.go", Content: []byte("package p\n")}, ""},
		{Document{Path: "unknown.zzz", Content: []byte("some text")}, "unsupported_language"},
		{Document{Path: "sdk", Gitlink: strings.Repeat("a", 40)}, ""},
		{Document{Path: "data.json", Content: []byte(`{"x":1}`)}, "unsupported_language"},
	} {
		t.Run(tc.doc.Path, func(t *testing.T) {
			g, report, err := Analyze(context.Background(), "coverage", []Document{tc.doc}, Options{})
			if err != nil {
				t.Fatal(err)
			}
			if graphOutline(t, g, tc.doc.Path) != "" {
				t.Fatal("invented declarations")
			}
			if _, ok := g.Node(tc.doc.ID()); !ok {
				t.Fatal("missing document")
			}
			if tc.diagnostic != "" && !hasDiagnostic(report, tc.diagnostic) {
				t.Fatal(report)
			}
			if tc.diagnostic == "" && len(report.Gaps()) != 0 {
				t.Fatal(report)
			}
		})
	}
}

// +case=A method's physical document is independent of its receiver's file.
// Shared organizations and occurrence nodes have no physical parent.
// +link=component://docs/backend/kinds.md#物理归属
func TestPhysicalLocation(t *testing.T) {
	docs := []Document{
		{Path: "src/model/types.go", Content: []byte("package model\ntype Box struct{}\n")},
		{Path: "src/model/methods.go", Content: []byte("package model\nfunc (b Box) Run() { work() }\nfunc work() {}\n")},
	}
	for _, level := range []analysis.Level{analysis.O0, analysis.O1, analysis.O2} {
		t.Run(string(level), func(t *testing.T) {
			g, _, err := Analyze(t.Context(), "physical", docs, Options{Level: level})
			if err != nil {
				t.Fatal(err)
			}
			methods := g.Find(docs[1].Path, pkg.Method, "Box.Run")
			if len(methods) != 1 {
				t.Fatal(methods)
			}
			rows := query(t, g, `MATCH (:Method {name:'Run'})-[:located_in]->(d:Document)-[:located_in]->(p:Directory)-[:located_in]->(parent:Directory)
				RETURN d.path AS file, p.path AS dir, parent.path AS parent`, nil)
			if len(rows) != 1 || rows[0]["file"] != docs[1].Path || rows[0]["dir"] != "src/model" || rows[0]["parent"] != "src" {
				t.Fatal(rows)
			}
			id := methods[0].ID
			for _, parent := range []string{docs[1].ID(), graph.DirectoryID("src/model"), graph.DirectoryID("src"), graph.DirectoryID(".")} {
				edges := g.RelationsFrom(id, pkg.LocatedIn)
				if len(edges) != 1 || edges[0].Target != parent || edges[0].Confidence != pkg.Exact || len(edges[0].Evidence) != 1 {
					t.Fatalf("physical parent of %s: got %v, want %s", id, edges, parent)
				}
				id = parent
			}
			for _, n := range g.Nodes() {
				edges := g.RelationsFrom(n.ID, pkg.LocatedIn)
				switch {
				case n.Kind == pkg.DocumentNodeKind, n.Kind == pkg.DirectoryNodeKind && n.Path != ".":
					continue
				case n.IsSymbol():
					if len(edges) != 1 || edges[0].Target != graph.DocumentID(n.Location.Path) || len(edges[0].Evidence) != 1 || edges[0].Evidence[0].Basis != "declaration_location" {
						t.Fatalf("symbol %s has wrong location: %v", n.ID, edges)
					}
				default:
					if len(edges) != 0 {
						t.Fatalf("unexpected location for %s: %v", n.ID, edges)
					}
				}
			}
			if got := g.RelationsTo(methods[0].ID, pkg.Declares); len(got) != 1 || got[0].Source != docs[1].ID() {
				t.Fatal("missing declaration contribution", got)
			}
			if !pkg.LocatedIn.IsStructural() || pkg.LocatedIn.IsDependency() || len(g.DirectoryDependencies()) != 0 {
				t.Fatal("physical location introduced a dependency")
			}
			deps := g.DocumentDependencies()
			if level == analysis.O0 {
				if len(deps) != 0 {
					t.Fatal(deps)
				}
				return
			}
			// The receiver type is the only cross-file use.
			if len(deps) != 1 || deps[0].Source != docs[1].ID() || deps[0].Target != docs[0].ID() || len(deps[0].SourceRelationIDs) == 0 {
				t.Fatal(deps)
			}
			for _, proof := range deps[0].SourceRelationIDs {
				if r := proofByID(t, g, proof); r.Kind != pkg.UsesType {
					t.Fatalf("unexpected dependency evidence: %+v", r)
				}
			}
		})
	}
}

// +case=Omitting a document never promotes its symbols to its parent directory.
func TestPhysicalLocationWithoutDocument(t *testing.T) {
	doc := Document{Path: "src/run.py", Content: []byte("def run(): pass\n")}
	g, _, err := Analyze(t.Context(), "selected", []Document{doc}, Options{Admission: &AdmissionPolicy{NodeKinds: []pkg.NodeKind{pkg.Function, pkg.DirectoryNodeKind}}})
	if err != nil {
		t.Fatal(err)
	}
	ids := g.SymbolIDs()
	if len(ids) != 1 || len(g.RelationsFrom(ids[0], pkg.LocatedIn)) != 0 || len(g.RelationsFrom(graph.DirectoryID("src"), pkg.LocatedIn)) != 1 {
		t.Fatal(ids, g.Relations())
	}
}
