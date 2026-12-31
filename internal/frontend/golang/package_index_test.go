package golang

import (
	"context"
	"errors"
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
		app:   {Path: app, Language: "go", Imports: []ir.Import{{Alias: "l"}}},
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
	idx := &packageIndex{Graph: x}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for range 2 {
		if err := idx.Analyze(ctx); !errors.Is(err, context.Canceled) || idx.imports != nil || idx.contributions != nil {
			t.Fatal("canceled", err)
		}
		if err := idx.Analyze(t.Context()); err != nil {
			t.Fatal(err)
		}
		if len(idx.contributions) != 1 || len(idx.imports) != 1 || !slices.Equal(idx.imports[item], []int{5, 7}) {
			t.Fatal(idx.contributions, idx.imports)
		}
		if got := idx.ScopeFiles(x.Files[lib]); !slices.Equal(got, []string{lib}) {
			t.Fatal(got)
		}
		if got := idx.ScopeFiles(x.Files[test]); !slices.Equal(got, []string{lib, test}) {
			t.Fatal(got)
		}
		if got := idx.importedFiles(x.Files[app])["l"]; !slices.Equal(got, []string{lib, lib}) {
			t.Fatal(got)
		}
		first := &idx.imports[item][0]
		if err := idx.Analyze(t.Context()); err != nil || first != &idx.imports[item][0] {
			t.Fatal("cache miss", err)
		}
		if err := idx.Analyze(ctx); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		idx.Release()
		idx.Release()
		if idx.byFile != nil || idx.contributions != nil || idx.imports != nil {
			t.Fatal("retained package state")
		}
	}
}
