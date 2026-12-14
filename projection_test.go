package codegraph

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/compforge/codegraph/pkg"
)

func projectForTest[N, R ~string](t *testing.T, g *Graph, project func(context.Context, ProjectionOptions) (*pkg.Projection[N, R], error), opts ProjectionOptions) *pkg.Projection[N, R] {
	t.Helper()
	v, err := project(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if v.Snapshot != g.Snapshot() {
		t.Fatalf("snapshot %q", v.Snapshot)
	}
	return v
}

func TestProjectionLevels(t *testing.T) {
	g := built(t, Options{})
	opts := ProjectionOptions{SourceKinds: []RelationKind{Calls}}
	symbols := projectForTest(t, g, g.SymbolGraph, opts)
	docs := projectForTest(t, g, g.DocumentGraph, opts)
	dirs := projectForTest(t, g, g.DirectoryGraph, opts)
	if len(symbols.Nodes) != 5 || len(symbols.Edges) != 5 || len(docs.Nodes) != 4 || len(docs.Edges) != 3 || len(dirs.Nodes) != 2 || len(dirs.Edges) != 1 {
		t.Fatalf("unexpected sizes: symbols %d/%d documents %d/%d directories %d/%d", len(symbols.Nodes), len(symbols.Edges), len(docs.Nodes), len(docs.Edges), len(dirs.Nodes), len(dirs.Edges))
	}
	helper := g.Find("helper.go", Function, "helper")[0].ID
	if !slices.Contains(symbols.Nodes, pkg.ProjectedNode[SymbolKind]{ID: helper, Kind: SymbolFunction}) ||
		!slices.ContainsFunc(symbols.Edges, func(e pkg.ProjectedEdge[SymbolRelationKind]) bool {
			return e.Kind == SymbolCalls && e.Source == helper && e.Target == helper
		}) {
		t.Fatal("lost recursive call")
	}
	e := dirs.Edges[0]
	if e.Kind != DirectoryDependsOn || e.Source != DirectoryID(".") || e.Target != DirectoryID("lib") || len(e.Paths) != 2 || e.Paths[0][0].ID == e.Paths[1][0].ID {
		t.Fatalf("call sites: %+v", e)
	}
	for _, p := range e.Paths {
		if len(p) != 1 || p[0].Kind != Calls || p[0].Location.Path != "main.go" || len(p[0].Evidence) == 0 {
			t.Fatalf("proof: %+v", p)
		}
	}
	again := projectForTest(t, g, g.DirectoryGraph, opts)
	if !reflect.DeepEqual(dirs, again) {
		t.Fatal("unstable order")
	}
	e.Paths[0][0].Evidence[0].Basis = "mutated"
	if !reflect.DeepEqual(again, projectForTest(t, g, g.DirectoryGraph, opts)) {
		t.Fatal("projection mutated the graph")
	}
}

// +case=Two calls in the same intermediate file form a path only through the same declaration.
func TestProjectionContinuousPaths(t *testing.T) {
	docs := []Document{
		{Path: "a/a.go", Content: []byte("package a\nimport \"example.org/m/b\"\nfunc A(){ b.B() }")},
		{Path: "b/b.go", Content: []byte("package b\nimport \"example.org/m/c\"\nfunc B(){ B(); c.C() }\nfunc Other(){ c.Unrelated() }")},
		{Path: "c/c.go", Content: []byte("package c\nfunc C(){}\nfunc Unrelated(){}")},
		{Path: "empty/info.txt", Content: []byte("text")},
	}
	g, _, err := Build(t.Context(), "snapshot", docs, Options{ModulePath: "example.org/m"})
	if err != nil {
		t.Fatal(err)
	}
	symbol := func(file, name string) string { return g.Find(file, Function, name)[0].ID }
	checkPath(t, g, g.SymbolGraph, SymbolDependsOn, symbol("a/a.go", "A"), symbol("b/b.go", "B"), symbol("c/c.go", "C"), symbol("c/c.go", "Unrelated"))
	checkPath(t, g, g.DocumentGraph, DocumentDependsOn, DocumentID("a/a.go"), DocumentID("b/b.go"), DocumentID("c/c.go"), DocumentID("empty/info.txt"))
	checkPath(t, g, g.DirectoryGraph, DirectoryDependsOn, DirectoryID("a"), DirectoryID("b"), DirectoryID("c"), DirectoryID("empty"))
}

func checkPath[N, R ~string](t *testing.T, g *Graph, project func(context.Context, ProjectionOptions) (*pkg.Projection[N, R], error), kind R, a, b, c, isolated string) {
	t.Helper()
	opts := ProjectionOptions{Endpoints: []string{a, c, isolated}, SourceKinds: []RelationKind{Calls}}
	if v := projectForTest(t, g, project, opts); len(v.Edges) != 0 || len(v.Nodes) != 3 {
		t.Fatalf("direct: %+v", v)
	}
	opts.MaxHops = 4
	v := projectForTest(t, g, project, opts)
	if len(v.Edges) != 1 || v.Edges[0].Kind != kind || v.Edges[0].Source != a || v.Edges[0].Target != c || len(v.Edges[0].Paths) != 1 {
		t.Fatalf("unrelated functions joined or path lost: %+v", v)
	}
	p := v.Edges[0].Paths[0]
	if len(p) != 2 || p[0].Target != p[1].Source {
		t.Fatalf("broken proof: %+v", p)
	}
	opts.Endpoints = append(opts.Endpoints, b)
	if slices.ContainsFunc(projectForTest(t, g, project, opts).Edges, func(e pkg.ProjectedEdge[R]) bool { return e.Source == a && e.Target == c }) {
		t.Fatal("skipped selected intermediate")
	}
}

// +case=Directory membership and code dependencies between the same endpoints have different meanings.
func TestProjectionNativeRelations(t *testing.T) {
	docs := []Document{
		{Path: "main.go", Content: []byte("package app\nfunc Work(){}")},
		{Path: "sub/use.go", Content: []byte("package sub\nimport \"example.org/app\"\nfunc Use(){app.Work()}")},
		{Path: "alias.go", Symlink: "main.go"}, {Path: "dir", Symlink: "sub"}, {Path: "lib", Gitlink: gitlinkCommit},
	}
	g, _, err := Build(t.Context(), "links", docs, Options{ModulePath: "example.org/app"})
	if err != nil {
		t.Fatal(err)
	}
	files := projectForTest(t, g, g.DocumentGraph, ProjectionOptions{})
	if !slices.Contains(files.Nodes, pkg.ProjectedNode[DocumentKind]{ID: DocumentID("alias.go"), Kind: DocumentSymlink}) ||
		!slices.Contains(files.Nodes, pkg.ProjectedNode[DocumentKind]{ID: DocumentID("lib"), Kind: DocumentGitlink}) {
		t.Fatal(files.Nodes)
	}
	links := projectForTest(t, g, g.DocumentGraph, ProjectionOptions{SourceKinds: []RelationKind{LinksTo}})
	if len(links.Edges) != 1 || links.Edges[0].Kind != DocumentLinksTo || links.Edges[0].Target != DocumentID("main.go") {
		t.Fatal(links)
	}
	dirs := projectForTest(t, g, g.DirectoryGraph, ProjectionOptions{})
	if len(dirs.Edges) != 2 || dirs.Edges[0].Kind != DirectoryDependsOn || dirs.Edges[1].Kind != DirectoryInDirectory {
		t.Fatal(dirs)
	}
	for _, edge := range dirs.Edges {
		if edge.Source != DirectoryID("sub") || edge.Target != DirectoryID(".") {
			t.Fatal(edge)
		}
	}
	if _, err := g.SymbolGraph(t.Context(), ProjectionOptions{SourceKinds: []RelationKind{LinksTo}}); err == nil {
		t.Fatal("links_to leaked into symbols")
	}
	if _, err := g.DocumentGraph(t.Context(), ProjectionOptions{SourceKinds: []RelationKind{InDirectory}}); err == nil {
		t.Fatal("in_directory leaked into documents")
	}
}

func TestProjectionLimitsAndSelection(t *testing.T) {
	g := built(t, Options{MaxResultRows: 1})
	if v := projectForTest(t, g, g.DocumentGraph, ProjectionOptions{Endpoints: []string{}}); len(v.Nodes)+len(v.Edges) != 0 {
		t.Fatal("empty selection returned results")
	}
	for _, opts := range []ProjectionOptions{{Endpoints: []string{DocumentID("main.go")}}, {MaxHops: -1}} {
		if v, err := g.SymbolGraph(t.Context(), opts); err == nil || v != nil {
			t.Fatalf("accepted %+v", opts)
		}
	}
	for _, opts := range []ProjectionOptions{{SourceKinds: []RelationKind{Calls}}, {MaxHops: 9}} {
		if v, err := g.DirectoryGraph(t.Context(), opts); !errors.Is(err, ErrQueryBudget) || v != nil {
			t.Fatalf("expected budget failure, got %+v %v", v, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if v, err := g.DocumentGraph(ctx, ProjectionOptions{}); !errors.Is(err, context.Canceled) || v != nil {
		t.Fatalf("canceled: %v %v", v, err)
	}
	tiny := built(t, Options{MaxResultBytes: 1})
	if v, err := tiny.DirectoryGraph(t.Context(), ProjectionOptions{}); !errors.Is(err, ErrQueryBudget) || v != nil {
		t.Fatalf("byte budget: %v %v", v, err)
	}
}

func TestProjectionHierarchyAndAdmission(t *testing.T) {
	docs := []Document{
		{Path: "app.go", Content: []byte(`package app; import "example.org/lib"; type Child interface{lib.Base}`)},
		{Path: "lib/base.go", Content: []byte(`package lib;type Base interface{Run()}`)},
	}
	g, _, err := Build(t.Context(), "rev", docs, Options{ModulePath: "example.org", Admission: AnalysisAdmission()})
	if err != nil {
		t.Fatal(err)
	}
	opts := ProjectionOptions{SourceKinds: []RelationKind{Extends}}
	symbols := projectForTest(t, g, g.SymbolGraph, opts)
	files := projectForTest(t, g, g.DocumentGraph, opts)
	if len(symbols.Edges) != 1 || symbols.Edges[0].Kind != SymbolExtends || len(files.Edges) != 1 || files.Edges[0].Kind != DocumentDependsOn || files.Edges[0].Paths[0][0].Kind != Extends {
		t.Fatal(symbols, files)
	}
	limited := built(t, Options{Admission: &AdmissionPolicy{NodeKinds: []NodeKind{DocumentNodeKind, Function}}})
	if v := projectForTest(t, limited, limited.DirectoryGraph, ProjectionOptions{}); len(v.Nodes) != 0 || len(v.Edges) != 0 {
		t.Fatalf("invented directory: %+v", v)
	}
}
