package golang

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +case=Go package lookup follows only package declarations and source
// import items. Distinct sites survive release and recomputation.
// +link=component://docs/frontend/go.md#声明与组织
func TestPackageIndex(t *testing.T) {
	const app = "app.go"
	const lib = "lib/base.go"
	const test = "lib/base_test.go"
	const other = "other.ts"
	x := ir.NewSources(ir.NewAnalysisScope(map[string]ir.Facts{
		app:   {Path: app, Language: "go", Imports: []ir.Import{{Alias: "l"}, {}, {Alias: "ambiguous"}}},
		lib:   {Path: lib, Language: "go"},
		test:  {Path: test, Language: "go"},
		other: {Path: other, Language: "typescript"},
	}))
	root := ir.SyntheticRef("lib")
	foreign := ir.SyntheticRef("other")
	x.Roots = map[string]Ref{lib: root, test: root, other: foreign}
	x.RegisterNode(ir.Node{Node: root.Node(), NodeKind: "Package", Name: "lib"})
	item := ir.ImportItemRef(app, 0, -1)
	add := func(path string, kind pkg.RelationKind, from, to Ref, at int) {
		x.AddEvidence(
			ir.EdgeKey{Source: from, Target: to, Kind: kind, Path: path, Span: ir.Span{Start: at, End: at + 1}},
			ir.Evidence{Confidence: ir.Exact},
		)
	}
	add(lib, pkg.Declares, ir.DocumentRef(lib), ir.DeclarationRef(lib, 0), 1)
	// Admit the test file first. SDK and fallback lookup still use path order.
	add(test, pkg.Declares, ir.DocumentRef(test), root, 3)
	add(lib, pkg.Declares, ir.DocumentRef(lib), root, 2)
	add(other, pkg.Declares, ir.DocumentRef(other), foreign, 4)
	add(app, pkg.Imports, ir.DocumentRef(app), root, 5)
	add(app, pkg.Imports, item, root, 5)
	add(other, pkg.Imports, ir.ImportItemRef(other, 0, -1), foreign, 6)
	add(app, pkg.Imports, item, root, 7)
	// Other edges at the same endpoints cannot supply another package.
	add(lib, pkg.Contains, ir.DocumentRef(lib), root, 8)
	add(other, pkg.Declares, ir.DocumentRef(other), root, 9)
	single := ir.ImportItemRef(app, 1, -1)
	add(app, pkg.Imports, single, root, 10)
	add(app, pkg.Aliases, single, root, 10)
	mixed := ir.ImportItemRef(app, 2, -1)
	add(app, pkg.Imports, mixed, root, 11)
	add(app, pkg.Imports, mixed, ir.DocumentRef("vendor"), 11)
	var c checker
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for range 2 {
		if err := c.init(ctx, x); !errors.Is(err, context.Canceled) || c.index != nil {
			t.Fatal("canceled", err)
		}
		if err := c.init(t.Context(), x); err != nil {
			t.Fatal(err)
		}
		idx := c.index
		if got := slices.Collect(idx.importTargets(app, 0)); !slices.Equal(got, []Ref{root, root}) {
			t.Fatal(got)
		}
		if _, ok := idx.importedPackage(app, 0); ok {
			t.Fatal("parallel import sites supplied a unique package")
		}
		if target, ok := idx.importedPackage(app, 1); !ok || target != root {
			t.Fatal("package alias hid the import", target, ok)
		}
		if _, ok := idx.importedPackage(app, 2); ok {
			t.Fatal("ignored a second target at a gitlink boundary")
		}
		if got := slices.Collect(idx.importTargets(other, 0)); len(got) != 0 {
			t.Fatal(got)
		}
		if got := idx.ScopeFiles(x.Files[lib]); !slices.Equal(got, []string{lib}) {
			t.Fatal(got)
		}
		if got := idx.ScopeFiles(x.Files[test]); !slices.Equal(got, []string{lib, test}) {
			t.Fatal(got)
		}
		want := map[string][]string{"l": {lib, lib}, "lib": {lib}, "ambiguous": {lib}}
		if got := idx.importedFiles(x.Files[app]); !reflect.DeepEqual(got, want) {
			t.Fatalf("imports = %v, want %v", got, want)
		}
		c.Release()
		c.Release()
		if c.index != nil || idx.byView != nil || idx.byFile != nil {
			t.Fatal("retained Go package views")
		}
	}
}

// +case=Receiver binding prepares topology before the embedded interface
// is bound. Releasing the Go checker leaves that same index for the compiler.
// +link=component://docs/resource.md#图视图与邻接索引
func TestPackageTopologyLifetime(t *testing.T) {
	ctx := t.Context()
	c, view := testChecker(t, map[string]string{
		"a.go": "package p; type Reader interface { Read() }",
		"b.go": "package p; type Stream interface { Reader }",
	})
	g := c.index.Graph
	g.BeginAnalysis(ir.Limits{})
	if c.loader().check(view) == nil {
		t.Fatal("missing package")
	}
	if err := c.bindHeritage(ctx, g, g.Scope.Names, 100); err != nil {
		t.Fatal(err)
	}
	if err := g.IndexHierarchy(ctx); err != nil {
		t.Fatal(err)
	}
	index := g.Index
	c.Release()
	if !reflect.DeepEqual(index, g.Index) {
		t.Fatal("checker released shared graph state")
	}
	base := ir.DeclarationRef("a.go", 0)
	child := ir.DeclarationRef("b.go", 0)
	var clauses []int
	for id, edge := range g.Resolution.Hierarchy.Clauses(child) {
		if edge.Target != base || edge.RelationKind != pkg.Extends {
			t.Fatalf("unexpected base: %+v", edge)
		}
		clauses = append(clauses, id)
	}
	if len(clauses) != 1 || !slices.Contains(slices.Collect(g.Topology().Incoming(base)), clauses[0]) {
		t.Fatalf("missing shared embedding edge: %v", clauses)
	}
}
