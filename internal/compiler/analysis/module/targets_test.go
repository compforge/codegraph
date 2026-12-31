package module_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/compiler/analysis/module"
	"github.com/compforge/codegraph/internal/frontend/ecmascript"
	"github.com/compforge/codegraph/internal/frontend/python"
	"github.com/compforge/codegraph/internal/ir"
)

func moduleGraph(t testing.TB, scope ir.AnalysisScope) *ir.Graph {
	t.Helper()
	g := ir.NewGraph(scope, ir.Limits{})
	if err := g.Index.DeclareSources(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := g.Index.PrepareImports(t.Context()); err != nil {
		t.Fatal(err)
	}
	return g
}

type countedPolicy struct {
	module.Policy
	resolutions int
}

func (p *countedPolicy) ImportPaths(f ir.Facts, imp ir.Import, lookup ir.ModuleLookup) []string {
	p.resolutions++
	return p.Policy.ImportPaths(f, imp, lookup)
}

// +case=Two items share one match. A missing member survives preparation
// without making the whole module missing or mutating the next batch's cache.
// +link=component://docs/ir/README.md#导入完整性
func TestStatementResolutionLifetime(t *testing.T) {
	f := ir.Facts{Path: "app.ts", Language: "typescript", Imports: []ir.Import{
		{Path: "./lib", Bindings: []ir.ImportBinding{{Name: "foo"}, {Name: "bar"}}},
		{Path: "./lib", Form: ir.FormDynamic},
	}}
	scope := ir.NewAnalysisScope(map[string]ir.Facts{f.Path: f, "lib.ts": {Path: "lib.ts", Language: "typescript"}})
	policy := &countedPolicy{Policy: ecmascript.Adapter{}}
	rules := module.Rules{Policy: policy}
	cache := &ir.ModuleCache{MayAdmit: func(string) bool { return false }}
	for range 2 {
		g := moduleGraph(t, scope)
		g.Preparation.Incremental.Modules = cache
		if err := rules.ModuleTargets(t.Context(), g, []string{f.Path}, 1); err != nil {
			t.Fatal(err)
		}
		x := g.Index
		row := x.ModuleResolution(f.Path, 0)
		dynamic := x.ModuleResolution(f.Path, 1)
		if policy.resolutions != 1 || !slices.Equal(row.Match().Documents, []string{"lib.ts"}) ||
			dynamic.Status != ir.ModuleDynamic || len(dynamic.Match().Documents) != 0 {
			t.Fatalf("lookups=%d static=%v dynamic=%v", policy.resolutions, row.Match(), dynamic.Match())
		}
		items := x.ModuleItems[f.Path]
		if len(row.Failures) != 0 {
			t.Fatal("name failure leaked from the previous batch")
		}
		x.RecordImportBinding(items[1].Ref, ir.BoundImport{}, "export_not_bound")
		g.FinishPreparation()
		if len(row.Match().Documents) != 0 || row.Failures[1].Name != "bar" || row.Status != ir.ModuleResolved {
			t.Fatalf("unexpected retained resolution: %+v", row)
		}
		for _, item := range items[:2] {
			if x.Nodes[item.Ref].Binding.ModuleStatus() != ir.ModuleResolved {
				t.Fatal("lost module decision", item.Ref)
			}
		}
		for range g.MissingModules() {
			t.Fatal("a missing name promoted a resolved module")
		}
	}
}

// +case=A later source can replace an existing match or satisfy an earlier miss.
// Recheck only sites whose lookup inputs changed.
// +link=component://docs/resource.md#跨批次复用模块匹配
func TestIncrementalModuleTargets(t *testing.T) {
	const source = "app.ts"
	f := ir.Facts{Path: source, Language: "typescript", Imports: []ir.Import{{Path: "./lib.js"}, {Path: "./util"}, {Path: "./dep/main"}}}
	files := map[string]ir.Facts{source: f, "lib.ts": {Language: "typescript"}}
	policy := &countedPolicy{Policy: ecmascript.Adapter{}}
	rules := module.Rules{Policy: policy}
	cache := &ir.ModuleCache{MayAdmit: func(name string) bool {
		return name == "lib.js" || name == "util.ts" || name == "dep" || name == "util.js"
	}}
	run := func(ctx context.Context, limit int) (*ir.Index, error) {
		g := moduleGraph(t, ir.NewAnalysisScope(files))
		g.Preparation.Incremental.Modules = cache
		err := rules.ModuleTargets(ctx, g, []string{source}, limit)
		return g.Index, err
	}
	check := func(count int, lib string, util, links []string) {
		t.Helper()
		x, err := run(t.Context(), 10)
		if err != nil {
			t.Fatal(err)
		}
		get := func(i int) ir.ModuleMatch { return x.ModuleResolution(source, i).Match() }
		if policy.resolutions != count || !slices.Equal(get(0).Documents, []string{lib}) || !slices.Equal(get(1).Documents, util) || !slices.Equal(get(2).Gitlinks, links) {
			t.Fatalf("lookups=%d, modules=%+v", policy.resolutions, []ir.ModuleMatch{get(0), get(1), get(2)})
		}
	}
	check(3, "lib.ts", nil, nil)
	files["other.ts"] = ir.Facts{Language: "typescript"}
	check(3, "lib.ts", nil, nil)
	files["lib.js"] = ir.Facts{Language: "javascript"}
	check(4, "lib.js", nil, nil)
	files["util.ts"] = ir.Facts{Language: "typescript"}
	check(5, "lib.js", []string{"util.ts"}, nil)
	files["dep"] = ir.Facts{Gitlink: "commit"}
	check(6, "lib.js", []string{"util.ts"}, []string{"dep"})
	if _, err := run(t.Context(), 2); !errors.Is(err, ir.ErrEvidenceLimit) {
		t.Fatal("cached match bypassed limit", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := run(ctx, 3); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	files["util.js"] = ir.Facts{Language: "javascript"}
	if _, err := run(t.Context(), 1); !errors.Is(err, ir.ErrEvidenceLimit) {
		t.Fatal(err)
	}
	check(8, "lib.js", []string{"util.ts", "util.js"}, []string{"dep"})
}

func TestModuleLookupInputs(t *testing.T) {
	f := ir.Facts{Path: "src/app.py", Language: "python", Imports: []ir.Import{{Path: "lib"}}}
	files := map[string]ir.Facts{f.Path: f, "src/lib.py": {Language: "python"}}
	policy := &countedPolicy{Policy: python.Adapter{}}
	rules := module.Rules{Policy: policy}
	var resolution ir.ResolutionContext
	cache := &ir.ModuleCache{MayAdmit: func(string) bool { return true }}
	key := f.Imports[0].Key(f.Path)
	check := func(lookups int, want ...string) {
		t.Helper()
		scope := ir.NewAnalysisScope(files)
		scope.Resolution = resolution
		g := moduleGraph(t, scope)
		g.Preparation.Incremental.Modules = cache
		if err := rules.ModuleTargets(t.Context(), g, []string{f.Path}, 10); err != nil {
			t.Fatal(err)
		}
		if got := g.Index.ModuleResolution(f.Path, 0).Match().Documents; !slices.Equal(got, want) || policy.resolutions != lookups {
			t.Fatalf("matched %v after %d lookups, want %v after %d", got, policy.resolutions, want, lookups)
		}
	}
	check(1, "src/lib.py")
	files["src/__init__.py"] = ir.Facts{Language: "python"}
	check(2)
	files["pyproject.toml"] = ir.Facts{Manifest: &ir.Manifest{Format: "pyproject"}}
	check(3, "src/lib.py")
	resolution.Imports = map[ir.ImportKey]ir.ImportResolution{key: {}}
	check(3)
	resolution.Imports[key] = ir.ImportResolution{Targets: []string{"src/lib.py"}}
	check(3, "src/lib.py")
	resolution.Imports = nil
	check(4, "src/lib.py")
}

// Measure the target pass over eight growing prefixes. Every importer
// first sees a missing target, then receives its own file one batch later.
func BenchmarkModuleTargets(b *testing.B) {
	for _, reuse := range []bool{false, true} {
		b.Run(fmt.Sprintf("reuse=%t", reuse), func(b *testing.B) {
			const batches = 8
			const width = 64
			var graphs []*ir.Graph
			var paths []string
			files := map[string]ir.Facts{}
			for i := range batches {
				for j := range width {
					name := fmt.Sprintf("use%d_%d.ts", i, j)
					paths = append(paths, name)
					files[name] = ir.Facts{Path: name, Language: "typescript", Imports: []ir.Import{{Path: fmt.Sprintf("./lib%d_%d", i, j)}}}
					if i > 0 {
						target := fmt.Sprintf("lib%d_%d.ts", i-1, j)
						files[target] = ir.Facts{Path: target, Language: "typescript"}
					}
				}
				scope := ir.NewAnalysisScope(files)
				snapshot := make(map[string]ir.Facts, len(files))
				for k, v := range files {
					snapshot[k] = v
				}
				scope.Files = snapshot
				graphs = append(graphs, moduleGraph(b, scope))
			}
			policy := &countedPolicy{Policy: ecmascript.Adapter{}}
			rules := module.Rules{Policy: policy}
			b.ReportAllocs()
			for b.Loop() {
				var cache *ir.ModuleCache
				if reuse {
					cache = &ir.ModuleCache{MayAdmit: func(name string) bool { _, ok := files[name]; return ok }}
				}
				for i, g := range graphs {
					g.Preparation.Incremental.Modules = cache
					if err := rules.ModuleTargets(b.Context(), g, paths[:(i+1)*width], len(paths)); err != nil {
						b.Fatal(err)
					}
				}
			}
			b.ReportMetric(float64(policy.resolutions)/float64(b.N), "resolutions/op")
		})
	}
}
