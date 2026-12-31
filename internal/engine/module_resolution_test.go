package engine

import (
	"reflect"
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/backend/graph"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=Track only paths eligible for this request and keep an unchanged
// solution until the missing module is actually admitted.
// +link=component://docs/resource.md#跨批次复用模块匹配
func TestModuleCacheScope(t *testing.T) {
	s, _ := dependencySession(t, map[string]string{
		"app.ts":   "import './lib.js'; import './outside'; export function start() {}",
		"lib.js":   "export const value = 1",
		"other.ts": "", "more.ts": "", "outside.ts": "",
	}, nil, Options{Level: analysis.O1})
	req := analysis.Request{Goal: analysis.All}
	req.Scope.Documents = []string{"app.ts", "other.ts", "more.ts", "lib.js"}
	for _, name := range req.Scope.Documents {
		req.Roots = append(req.Roots, analysis.DocumentRoot(name))
	}
	b, err := s.config.newBatch()
	if err != nil {
		t.Fatal(err)
	}
	e, err := s.newEvaluator(t.Context(), req, b)
	if err != nil {
		t.Fatal(err)
	}
	cache := e.incremental.Modules
	other, err := s.newEvaluator(t.Context(), req, b)
	if err != nil {
		t.Fatal(err)
	}
	exports := e.incremental.Exports
	if cache == nil || cache == other.incremental.Modules || exports == nil || exports == other.incremental.Exports {
		t.Fatal("expected request-local module and export solutions")
	}
	var first *ir.ModuleSolution
	var start *ir.BindingTarget
	_, _, err = e.run(t.Context(), func(_ *graph.Graph, report analysis.Report) {
		values := exports.Bindings[ir.ExportKey{Path: "app.ts", Name: "start"}].Values
		if len(values) != 1 || start != nil && start != &values[0] {
			t.Fatal("unchanged export was lost or recomputed")
		}
		start = &values[0]
		entries := cache.ByFile["app.ts"]
		if len(entries) != 2 || entries[0] == nil || entries[1] == nil || len(entries[1].Missing) != 0 {
			t.Fatalf("unexpected scoped entries %v", entries)
		}
		switch len(report.Documents) {
		case 1:
			first = entries[0]
			if !slices.Equal(first.Missing, []string{"lib.js"}) {
				t.Fatalf("missing paths %v", first.Missing)
			}
		case 3:
			if entries[0] != first {
				t.Fatal("unrelated files invalidated the match")
			}
		case 4:
			if entries[0] == first || !slices.Equal(entries[0].Match.Documents, []string{"lib.js"}) {
				t.Fatalf("stale match %+v", entries[0])
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
}

// +case=Every publication must agree with a clean build of exactly its
// documents, including late configuration and previously missing targets.
// +link=component://docs/scheduler.md#根据导入事实调度
func TestModuleResolutionAcrossBatches(t *testing.T) {
	for _, tc := range []struct {
		name    string
		paths   []string
		sources []string
	}{
		{"go-import-name", []string{"main.go", "go.mod", "extra.go", "oddpath/lib.go"}, []string{
			"package main\nimport \"example.org/demo/oddpath\"\nfunc main(){actual.Run()}", "module example.org/demo\n", "package main", "package actual\nfunc Run(){}",
		}},
		{"go-package", []string{"lib/z.go", "lib/a.go", "other.go", "go.mod"}, []string{
			"package lib\nfunc Run() {}", "package lib\nfunc Other() { Run() }", "package main", "module example.org/demo\n",
		}},
		{"python-parent", []string{"p/work.py", "p/other.py", "p/__init__.py", "p/__init__.pyi"}, []string{
			"def run(): pass\n", "def other(): pass\n", "", "",
		}},
		{"nested-members", []string{"z.ts", "a.ts", "client.ts", "more.ts"}, []string{
			"export class Work { constructor() {} run() {} }", "export {Work} from './z'",
			"import {Work} from './a'; export function start(){const w = new Work(); w.run()}", "export const extra = 1",
		}},
		{"reexport-cycle", []string{"app.ts", "api.ts", "mid.ts", "impl.ts"}, []string{
			"import {run} from './api'; export function start(){run()}",
			"export * from './mid'", "export * from './api'; export * from './impl'", "export function run() {}",
		}},
		{"local-export", []string{"main.ts", "api.ts", "spare.ts", "lib.ts"}, []string{
			"import {load} from './api'; export function run(){load()}",
			"import {read} from './lib'; export {read as load}", "export const spare=1", "export function read() {}",
		}},
		{"named-reexports", []string{"app.ts", "api.ts", "one.ts", "two.ts"}, []string{
			"import {load, save} from './api'; export function start(){load(); save()}",
			"export {read as load} from './one'; export {write as save} from './two'",
			"export function read() {}", "export function write() {}",
		}},
		{"ambiguous-star", []string{"app.ts", "api.ts", "one.ts", "two.ts"}, []string{
			"import {run} from './api'; export function start(){run()}",
			"export * from './one'; export * from './two'", "export function run() {}", "export function run() {}",
		}},
		{"replaced-source", []string{"app.ts", "api.ts", "impl.ts", "impl.js"}, []string{
			"import {run} from './api'; export function start(){run()}",
			"export {run} from './impl.js'", "export function run() {}", "export function run() {}",
		}},
		{"python-reexport", []string{"app.py", "api.py", "bridge.py", "impl.py"}, []string{
			"from api import run\nrun()\n", "from bridge import run\n", "from impl import run\n", "def run(): pass\n",
		}},
		{"typescript", []string{"app.ts", "api.ts", "unrelated.ts", "api.js"}, []string{
			"import {run} from './api.js'; export function start(){run()}",
			"export function run() {}", "export const spare = 1", "export function run() {}",
		}},
		{"javascript", []string{"app.js", "src/lib.ts", "other.js", "tsconfig.json"}, []string{
			"import {run} from './out/lib.js'; export function start(){run()}",
			"export function run() {}", "export const spare=1", `{"compilerOptions":{"rootDir":"src","outDir":"out"}}`,
		}},
		{"package", []string{"app.ts", "pkg/start.ts", "other.ts", "pkg/package.json"}, []string{
			"import {run} from 'lib'; export function start(){run()}",
			"export function run(){}", "export const spare=1", `{"name":"lib","exports":"./start.ts"}`,
		}},
		{"overloads", []string{"z.ts", "a.ts", "consumer.ts", "extra.ts"}, []string{
			"export function run(n: number): number; export function run(n: string): string; export function run(n: any){return n}",
			"export {run} from './z'", "import {run} from './a'; export function test(){return run(1)}", "export const other=1",
		}},
		{"python-project", []string{"app/main.py", "app/pyproject.toml", "other/jobs.py", "app/src/jobs.pyi"}, []string{
			"from jobs import run\ndef entry(): return run()\n", "[project]\nname='app'\n", "def run(): pass\n", "def run(): ...\n",
		}},
		{"python", []string{"src/app.py", "src/lib.py", "src/__init__.py", "pyproject.toml"}, []string{
			"import lib\nlib.run()\n", "def run(): pass\n", "", "[project]\nname = 'sample'\n",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{}
			for i, p := range tc.paths {
				files[p] = tc.sources[i]
			}
			session, source := dependencySession(t, files, nil, Options{})
			for _, level := range []analysis.Level{analysis.O0, analysis.O1, analysis.O2} {
				for _, order := range [][]int{{0, 1, 2, 3}, {3, 0, 1, 2}} {
					req := analysis.Request{Level: level, Goal: analysis.All}
					for _, i := range order {
						req.Roots = append(req.Roots, analysis.DocumentRoot(tc.paths[i]))
					}
					batches := 0
					_, _, err := session.Stream(t.Context(), req, func(g *graph.Graph, report analysis.Report) {
						batches++
						var docs []Document
						for _, name := range report.Documents {
							docs = append(docs, source.files[name])
						}
						want, r, err := Analyze(t.Context(), "revision", docs, Options{Level: level})
						if err != nil {
							t.Fatal(err)
						}
						if !reflect.DeepEqual(g.Nodes(), want.Nodes()) || !reflect.DeepEqual(g.Relations(), want.Relations()) || !reflect.DeepEqual(g.DocumentDependencies(), want.DocumentDependencies()) || !reflect.DeepEqual(g.DirectoryDependencies(), want.DirectoryDependencies()) || !reflect.DeepEqual(semanticReport(g.Report()), semanticReport(r)) {
							t.Fatalf("%s order %v: different result for %v", level, order, report.Documents)
						}
					})
					if err != nil || batches != 3 {
						t.Fatalf("batches=%d, err=%v", batches, err)
					}
				}
			}
		})
	}
}
