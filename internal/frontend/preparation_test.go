package frontend_test

import (
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/compforge/codegraph/internal/frontend"
	"github.com/compforge/codegraph/internal/frontend/adapters"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +case=The same extraction can be external in one snapshot and local in
// another. Package shadowing adds references only to the second snapshot.
// +link=component://docs/ir/README.md#事实的生命周期
func TestSnapshotResolution(t *testing.T) {
	extract := func(path, src string) ir.Facts {
		t.Helper()
		f, err := frontend.Extract(t.Context(), path, []byte(src), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	const path = "app.go"
	app := extract(path, `package app
import "example.org/lib"
func run(){ lib.Run(len("abc")) }`)
	files := map[string]ir.Facts{path: app, "go.mod": extract("go.mod", "module example.org/app\n")}
	prepare := func(files map[string]ir.Facts) ir.AnalysisScope {
		t.Helper()
		input, issues := frontend.Prepare(ir.NewSources(ir.NewAnalysisScope(files)), ir.AnalysisPlan{})
		if len(issues) != 0 {
			t.Fatal(issues)
		}
		return input.Graph.Scope
	}
	before := prepare(files)
	expanded := maps.Clone(files)
	expanded["lib/go.mod"] = extract("lib/go.mod", "module example.org/lib\n")
	expanded["lib/lib.go"] = extract("lib/lib.go", "package lib; func Run(int){}")
	expanded["shadow.go"] = extract("shadow.go", "package app; func len(string) int { return 1 }")
	after := prepare(expanded)

	canResolveRun := func(scope ir.AnalysisScope) bool {
		for call := range scope.Resolution.CandidateCalls(app) {
			if call.Name == "Run" {
				return true
			}
		}
		return false
	}
	for _, scope := range []ir.AnalysisScope{before, prepare(files)} {
		if !scope.Resolution.ExternalImport(path, 0) || canResolveRun(scope) {
			t.Fatal("missing module should stay outside repository lookup")
		}
	}
	if after.Resolution.ExternalImport(path, 0) || !canResolveRun(after) {
		t.Fatal("supplied module did not enter repository lookup")
	}
	hasLen := func(f ir.Facts) bool {
		return slices.ContainsFunc(f.References, func(r ir.Reference) bool { return r.Name == "len" })
	}
	if !hasLen(after.Files[path]) || hasLen(before.Files[path]) || hasLen(expanded[path]) || hasLen(files[path]) {
		t.Fatal("package-level shadowing crossed snapshot boundaries")
	}
}

// +case=Project configuration precedes preparation even when its unit
// sorts last. Dialects share one environment while retaining their tags.
// +link=component://docs/frontend/README.md
func TestPrepareUnits(t *testing.T) {
	scope := ir.NewAnalysisScope(map[string]ir.Facts{
		"a": {Language: "dialect"}, "b": {Language: "base"}, "z": {Language: "project"},
	})
	for _, structure := range []bool{true, false} {
		scope.Names = []string{"z", "b", "a"}
		var events []string
		registry := frontend.Registry(func(name string) adapters.Adapter {
			switch name {
			case "dialect":
				return adapters.Adapter{CompileAs: "base"}
			case "project":
				return adapters.Adapter{Configure: func(_ *ir.AnalysisScope, paths []string) []ir.Finding {
					events = append(events, paths...)
					return nil
				}}
			case "base":
				return adapters.Adapter{Prepare: func(s *ir.AnalysisScope, paths []string) {
					if s.Files["a"].Language != "dialect" || len(s.Files) != 3 {
						t.Fatal("missing snapshot or dialect")
					}
					events = append(events, paths...)
				}}
			default:
				t.Fatalf("unexpected adapter %q", name)
				return adapters.Adapter{}
			}
		})
		input, _ := registry.Prepare(ir.NewSources(scope), ir.AnalysisPlan{StructureOnly: structure})
		want := []string{"z"}
		if !structure {
			want = append(want, "a", "b")
		}
		if !slices.Equal(events, want) || len(input.Units) != 2 || !slices.Equal(input.Units[0].Paths, []string{"a", "b"}) {
			t.Fatalf("structure=%t events=%v units=%v", structure, events, input.Units)
		}
	}
}

// +case=An isolated go.mod overrides the caller hint and contributes a module at O0.
// +link=component://docs/ir/README.md#事实的生命周期
func TestManifestOnlyScope(t *testing.T) {
	f, err := frontend.Extract(t.Context(), "go.mod", []byte("module example.org/actual\n"), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	scope := ir.NewAnalysisScope(map[string]ir.Facts{f.Path: f})
	scope.Resolution = scope.Resolution.WithGoModule("example.org/hint")
	input, findings := frontend.Prepare(ir.NewSources(scope), ir.AnalysisPlan{StructureOnly: true})
	_, module, _ := input.Graph.Scope.Resolution.GoModule(".")
	if len(findings) != 1 || findings[0].Code != "conflicting_module_context" || module != "example.org/actual" || scope.Resolution.GoModuleHints["."] != "example.org/hint" {
		t.Fatalf("configuration=%v original=%v findings=%v", module, scope.Resolution.GoModuleHints, findings)
	}
	x := input.Graph.Index
	if err := x.DeclareSources(t.Context()); err != nil {
		t.Fatal(err)
	}
	if root := x.Nodes[x.Roots[f.Path]]; root.NodeKind != "Module" || root.Name != module || len(x.Edges) != 2 {
		t.Fatalf("go.mod root: %+v", root)
	}
}

// +case=Empty documents can establish namespaces. Two files in a Go package
// share one root while retaining separate declaration sites and budgets.
// +link=component://docs/ir/README.md#声明与符号身份
func TestSourceNamespaces(t *testing.T) {
	ctx := t.Context()
	g := ir.NewSources(ir.AnalysisScope{})
	add := func(p, src string) {
		t.Helper()
		f, err := frontend.Extract(ctx, p, []byte(src), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		g.AddDocument(f)
	}
	add("lib/z.go", "package lib\nfunc Run() {}")
	add("empty.ts", "")
	add("p/__init__.py", "")
	if err := g.ForkSources().Index.DeclareSources(ctx); err != nil {
		t.Fatal(err)
	}
	x := g.Index
	root := x.Roots["lib/z.go"]
	if len(x.Roots) != 3 || x.Nodes[root].Name != "lib" || x.Nodes[x.Roots["empty.ts"]].NodeKind != "Module" || x.Nodes[x.Roots["p/__init__.py"]].NodeKind != "Package" || !slices.Equal(x.Namespace(root).Members("Run"), []ir.Ref{ir.DeclarationRef("lib/z.go", 0)}) {
		t.Fatalf("missing document namespaces or members: %v", x.Roots)
	}
	if len(x.Edges) != 9 || x.EvidenceCount != 9 {
		t.Fatal(x.Edges)
	}
	add("lib/a.go", "// comment\npackage lib")
	failed := g.ForkSources()
	failed.BeginAnalysis(ir.Limits{Relations: 10})
	if err := failed.Index.DeclareSources(ctx); !errors.Is(err, ir.ErrEdgeLimit) || len(x.Edges) != 9 || len(x.Roots) != 3 {
		t.Fatal("partial root after budget failure", err)
	}
	work := g.ForkSources()
	work.BeginAnalysis(ir.Limits{Entities: len(x.Nodes), Relations: 11, Evidence: 11})
	if err := work.Index.DeclareSources(ctx); err != nil {
		t.Fatal(err)
	}
	if x.Roots["lib/a.go"] != root || len(x.Edges) != 11 || x.EvidenceCount != 11 {
		t.Fatal("package not shared", x.Roots)
	}
	for _, kind := range []pkg.RelationKind{pkg.Declares, pkg.InNamespace} {
		if _, ok := x.EdgeID(ir.EdgeKey{Source: ir.DocumentRef("lib/a.go"), Target: root, Kind: kind, Path: "lib/a.go", Span: ir.Span{Start: 11, End: 22}}); !ok {
			t.Fatalf("missing second site for %s", kind)
		}
	}
}
