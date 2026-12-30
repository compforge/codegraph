package codegraph

import (
	"errors"
	"io/fs"
	"reflect"
	"slices"
	"testing"
)

func dependencySession(t *testing.T, files map[string]string, components []Component, opts Options) (*Session, *recordingSource) {
	t.Helper()
	snapshot := Snapshot{ID: "revision", Components: components}
	src := &recordingSource{files: make(map[string]Document)}
	for name, content := range files {
		snapshot.Documents = append(snapshot.Documents, name)
		src.files[name] = Document{Path: name, Content: []byte(content)}
	}
	return openSession(t, snapshot, src, opts), src
}

// +case=An importer reveals the next document without loading unrelated source.
// A cycle terminates and the published graph matches explicit analysis.
// +link=component://docs/analysis.md#按静态导入补充文档
func TestSessionFollowImports(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  []string
	}{
		{"typescript", map[string]string{
			"run.ts":       "import {load} from './api.js'; export function run(){return load()}",
			"api.ts":       "export {load} from './lib'",
			"lib/index.ts": "import './run'; export function load(){}",
			"unused.ts":    "export function load(){}",
		}, []string{"run.ts", "api.ts", "lib/index.ts"}},
		{"python", map[string]string{
			"app/main.py":     "from .service import load\ndef run():\n    return load()\n",
			"app/service.py":  "def load(): pass\n",
			"app/__init__.py": "",
			"service.py":      "def load(): pass\n",
		}, []string{"app/main.py", "app/__init__.py", "app/service.py"}},
		{"go", map[string]string{
			"cmd/main.go":         "package main\nfunc main(){ run() }",
			"cmd/run.go":          "package main\nimport \"example.org/demo/store\"\nfunc run(){ store.Save() }",
			"go.mod":              "module example.org/demo\n",
			"store/store.go":      "package store\nfunc Save(){}",
			"store/store_test.go": "package store\nfunc TestStore(){}",
			"other/unrelated.go":  "package other",
		}, []string{"cmd/main.go", "cmd/run.go", "go.mod", "store/store.go"}},
		{"output", map[string]string{
			"use.mjs":       "import {load} from './out/api.js'; export function run(){load()}",
			"tsconfig.json": `{"compilerOptions":{"rootDir":"src","outDir":"out"}}`,
			"src/api.ts":    "export function load(){}",
			"src/unused.ts": "export function other(){}",
		}, []string{"use.mjs", "tsconfig.json", "src/api.ts"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, src := dependencySession(t, tc.files, nil, Options{})
			roots := []Root{DocumentRoot(tc.want[0])}
			var batches []int
			g, r, err := s.Analyze(t.Context(), AnalysisRequest{Roots: roots, FollowImports: true, OnPublish: func(_ *Graph, r SessionReport) {
				batches = append(batches, r.Materials.Submitted)
				if len(batches) == 1 && (r.Status != AnalysisPartial || len(r.Pending) == 0) {
					t.Fatalf("first report %+v", r)
				}
			}})
			if err != nil || r.Status != AnalysisComplete || !slices.Equal(src.reads, tc.want) {
				t.Fatalf("reads=%v pending=%v err=%v", src.reads, r.Pending, err)
			}
			if tc.name == "typescript" && !slices.Equal(batches, []int{1, 3}) {
				t.Fatalf("unexpected chain batches %v", batches)
			}
			var docs []Document
			for _, name := range tc.want {
				docs = append(docs, src.files[name])
			}
			want, report, err := Analyze(t.Context(), "revision", docs, Options{})
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(g.Nodes(), want.Nodes()) || !reflect.DeepEqual(g.Relations(), want.Relations()) || !reflect.DeepEqual(semanticReport(g.Report()), semanticReport(report)) {
				t.Fatal("expanded graph differs from explicit analysis")
			}
			found := false
			for _, rel := range g.Relations() {
				if rel.Kind == Calls {
					found = true
					break
				}
			}
			if !found {
				t.Fatal("did not resolve the imported call")
			}
			_, local, err := s.Analyze(t.Context(), AnalysisRequest{Roots: roots})
			if err != nil || !slices.Equal(local.Documents, tc.want[:1]) {
				t.Fatalf("implicit expansion: %v err=%v", local.Documents, err)
			}
		})
	}
}

// +case=New candidates respect both the request scope and the snapshot boundary.
// +link=component://docs/analysis.md#按静态导入补充文档
func TestSessionImportScope(t *testing.T) {
	files := map[string]string{
		"app/run.ts":        "import './dep'; import '../vendor/private'; import '../lib/api'; import 'external'; const p = 'late'; import(p)",
		"app/dep.ts":        "import '../lib/api'",
		"app/late.ts":       "export function late(){}",
		"lib/api.ts":        "export function api(){}",
		"vendor/private.ts": "export function privateFunction(){}",
		"external.ts":       "export function external(){}",
	}
	components := []Component{{Root: "app"}, {Root: "lib"}, {Root: "vendor"}}
	for _, tc := range []struct {
		scope SearchScope
		opts  Options
		want  []string
	}{
		{SearchScope{Components: []string{"app", "lib"}}, Options{}, []string{"app/run.ts", "app/dep.ts", "lib/api.ts"}},
		{SearchScope{Documents: []string{"app/run.ts", "lib/api.ts"}}, Options{}, []string{"app/run.ts", "lib/api.ts"}},
		{SearchScope{}, Options{Scope: []string{"app"}}, []string{"app/run.ts", "app/dep.ts"}},
	} {
		s, src := dependencySession(t, files, components, tc.opts)
		_, r, err := s.Analyze(t.Context(), AnalysisRequest{Roots: []Root{DocumentRoot("app/run.ts")}, Scope: tc.scope, FollowImports: true})
		if err != nil || r.Status != AnalysisComplete || !slices.Equal(src.reads, tc.want) {
			t.Fatalf("reads %v want %v err=%v", src.reads, tc.want, err)
		}
	}
}

func TestSessionImportOverride(t *testing.T) {
	const source = "import {work} from './direct'; export function run(){work()}"
	facts := extractTestFacts(t, newTestExtractor(t, nil), "main.ts", source)
	for _, targets := range [][]string{nil, {"mapped.ts"}} {
		opts := Options{Imports: []ImportResolution{{Document: "main.ts", Import: facts.Imports[0], Targets: targets, Confidence: Exact}}}
		s, src := dependencySession(t, map[string]string{"main.ts": source, "direct.ts": "export function work(){}", "mapped.ts": "export function work(){}"}, nil, opts)
		_, _, err := s.Analyze(t.Context(), AnalysisRequest{Roots: []Root{DocumentRoot("main.ts")}, FollowImports: true})
		if err != nil || !slices.Equal(src.reads, append([]string{"main.ts"}, targets...)) {
			t.Fatalf("override %v reads=%v err=%v", targets, src.reads, err)
		}
	}
}

func TestSessionImportLimit(t *testing.T) {
	s, src := dependencySession(t, map[string]string{"a.ts": "import './b'", "b.ts": "import './c'", "c.ts": "import './a'", "unused.ts": "export {}"}, nil, Options{MaxDocuments: 2})
	g, r, err := s.Analyze(t.Context(), AnalysisRequest{Roots: []Root{DocumentRoot("a.ts")}, FollowImports: true})
	if !errors.Is(err, ErrBuildBudget) || g == nil || r.Status != AnalysisPartial || !slices.Equal(src.reads, []string{"a.ts", "b.ts"}) || !slices.Equal(r.Pending, []string{"c.ts"}) {
		t.Fatalf("reads=%v pending=%v err=%v", src.reads, r.Pending, err)
	}
}

// +case=The last publication survives a read failure in the second wave of
// the following batch. The uncommitted importer remains pending too.
// +link=component://docs/analysis.md#按静态导入补充文档
func TestSessionDiscoveredReadFailure(t *testing.T) {
	s, src := dependencySession(t, map[string]string{"a.ts": "import './b'", "b.ts": "import './c'", "c.ts": "export {}"}, nil, Options{})
	delete(src.files, "c.ts")
	var first *Graph
	g, r, err := s.Analyze(t.Context(), AnalysisRequest{Roots: []Root{DocumentRoot("a.ts")}, FollowImports: true, OnPublish: func(graph *Graph, report SessionReport) {
		if first != nil || !slices.Equal(report.Pending, []string{"b.ts"}) {
			t.Fatalf("unexpected publication: %v", report.Pending)
		}
		first = graph
	}})
	if !errors.Is(err, fs.ErrNotExist) || g == nil || g != first || r.Status != AnalysisPartial || !slices.Equal(r.Documents, []string{"a.ts"}) || !slices.Equal(r.Pending, []string{"b.ts", "c.ts"}) {
		t.Fatalf("published=%v pending=%v err=%v", r.Documents, r.Pending, err)
	}
}

func TestSessionPackageManifestRoot(t *testing.T) {
	s, src := dependencySession(t, map[string]string{
		"app/main.ts":            "import {work} from 'util'; export function run(){work()}",
		"lib/package.json":       `{"name":"util","main":"./index.js"}`,
		"lib/index.ts":           "export function work(){}",
		"unrelated/package.json": `{"name":"other"}`,
	}, nil, Options{})
	g, r, err := s.Analyze(t.Context(), AnalysisRequest{Roots: []Root{DocumentRoot("app/main.ts"), DocumentRoot("lib/package.json")}, FollowImports: true})
	if err != nil || r.Status != AnalysisComplete || !slices.Equal(src.reads, []string{"app/main.ts", "lib/package.json", "lib/index.ts"}) {
		t.Fatalf("reads=%v err=%v", src.reads, err)
	}
	run := g.Find("app/main.ts", Function, "run")
	if len(run) != 1 || len(g.RelationsFrom(run[0].ID, Calls)) != 1 {
		t.Fatal("package entry did not bind")
	}
}

// +case=An importer must wait for a nested module boundary before reading
// source that an ancestor module might otherwise claim.
// +link=component://docs/analysis.md#按静态导入补充文档
func TestSessionNestedModuleBoundary(t *testing.T) {
	files := map[string]string{
		"main.go":       "package demo\nimport \"example.org/demo/nested\"\nfunc Run(){ nested.Call() }",
		"go.mod":        "module example.org/demo\n",
		"nested/go.mod": "module example.org/other\n",
		"nested/lib.go": "package nested\nfunc Call(){}",
	}
	s, src := dependencySession(t, files, nil, Options{})
	_, r, err := s.Analyze(t.Context(), AnalysisRequest{Roots: []Root{DocumentRoot("main.go")}, FollowImports: true})
	if err != nil || r.Status != AnalysisComplete || !slices.Equal(src.reads, []string{"main.go", "go.mod", "nested/go.mod"}) {
		t.Fatalf("reads=%v err=%v", src.reads, err)
	}
}

func TestSessionLinkBoundaryAcrossBatches(t *testing.T) {
	for _, names := range [][]string{{"pkg", "pkg/a.ts"}, {"pkg/a.ts", "pkg"}} {
		s, src := dependencySession(t, map[string]string{"pkg": "", "pkg/a.ts": "export {}"}, nil, Options{})
		src.files["pkg"] = Document{Path: "pkg", Symlink: "other"}
		g, r, err := s.Analyze(t.Context(), AnalysisRequest{Roots: []Root{DocumentRoot(names[0]), DocumentRoot(names[1])}})
		if err == nil || g == nil || r.Status != AnalysisPartial || !slices.Equal(r.Pending, names[1:]) {
			t.Fatalf("%v: pending=%v err=%v", names, r.Pending, err)
		}
	}
}
