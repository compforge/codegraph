package engine

import (
	"errors"
	"io/fs"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/backend/graph"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

func dependencySession(t *testing.T, files map[string]string, components []pkg.Component, opts Options) (*Session, *recordingSource) {
	t.Helper()
	snapshot := analysis.Snapshot{ID: "revision", Components: components}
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
func TestSessionDependencies(t *testing.T) {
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
		}, []string{"app/main.py", "app/service.py", "app/__init__.py"}},
		{"go", map[string]string{
			"cmd/main.go":         "package main\nfunc main(){ run() }",
			"cmd/run.go":          "package main\nimport \"example.org/demo/store\"\nfunc run(){ store.Save() }",
			"go.mod":              "module example.org/demo\n",
			"store/store.go":      "package store\nfunc Save(){}",
			"store/store_test.go": "package store\nfunc TestStore(){}",
			"other/unrelated.go":  "package other",
		}, []string{"cmd/main.go", "go.mod", "cmd/run.go", "store/store.go"}},
		{"output", map[string]string{
			"use.mjs":       "import {load} from './out/api.js'; export function run(){load()}",
			"tsconfig.json": `{"compilerOptions":{"rootDir":"src","outDir":"out"}}`,
			"src/api.ts":    "export function load(){}",
			"src/unused.ts": "export function other(){}",
		}, []string{"use.mjs", "tsconfig.json", "src/api.ts"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, src := dependencySession(t, tc.files, nil, Options{})
			roots := []analysis.Root{analysis.DocumentRoot(tc.want[0])}
			var batches []int
			g, r, err := s.Stream(t.Context(), analysis.Request{Roots: roots, Goal: analysis.Dependencies}, func(_ *graph.Graph, r analysis.Report) {
				batches = append(batches, r.Materials.Submitted)
				if len(batches) == 1 && (r.Status != analysis.Partial || len(r.Pending) == 0) {
					t.Fatalf("first report %+v", r)
				}
			})
			if err != nil || r.Status != analysis.Complete || !slices.Equal(src.reads, tc.want) {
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
				if rel.Kind == pkg.Calls {
					found = true
					break
				}
			}
			if !found {
				t.Fatal("did not resolve the imported call")
			}
			_, local, err := s.Analyze(t.Context(), analysis.Request{Roots: roots})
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
	components := []pkg.Component{{Root: "app"}, {Root: "lib"}, {Root: "vendor"}}
	for _, tc := range []struct {
		scope analysis.Scope
		opts  Options
		want  []string
	}{
		{analysis.Scope{Components: []string{"app", "lib"}}, Options{}, []string{"app/run.ts", "app/dep.ts", "lib/api.ts"}},
		{analysis.Scope{Directories: []string{"app"}}, Options{}, []string{"app/run.ts", "app/dep.ts"}},
		{analysis.Scope{Documents: []string{"app/run.ts", "lib/api.ts"}}, Options{}, []string{"app/run.ts", "lib/api.ts"}},
		{analysis.Scope{}, Options{Scope: []string{"app"}}, []string{"app/run.ts", "app/dep.ts"}},
	} {
		s, src := dependencySession(t, files, components, tc.opts)
		_, r, err := s.Analyze(t.Context(), analysis.Request{Roots: []analysis.Root{analysis.DocumentRoot("app/run.ts")}, Scope: tc.scope, Goal: analysis.Dependencies})
		if err != nil || r.Status != analysis.Complete || !slices.Equal(src.reads, tc.want) {
			t.Fatalf("reads %v want %v err=%v", src.reads, tc.want, err)
		}
	}
}

func TestSessionImportOverride(t *testing.T) {
	const source = "import {work} from './direct'; export function run(){work()}"
	facts := extractTestFacts(t, newTestExtractor(t, nil), "main.ts", source)
	for _, targets := range [][]string{nil, {"mapped.ts"}} {
		opts := Options{Imports: []ImportResolution{{Document: "main.ts", Import: facts.Imports[0], Targets: targets, Confidence: pkg.Exact}}}
		s, src := dependencySession(t, map[string]string{"main.ts": source, "direct.ts": "export function work(){}", "mapped.ts": "export function work(){}"}, nil, opts)
		_, _, err := s.Analyze(t.Context(), analysis.Request{Roots: []analysis.Root{analysis.DocumentRoot("main.ts")}, Goal: analysis.Dependencies})
		if err != nil || !slices.Equal(src.reads, append([]string{"main.ts"}, targets...)) {
			t.Fatalf("override %v reads=%v err=%v", targets, src.reads, err)
		}
	}
}

func TestSessionImportLimit(t *testing.T) {
	s, src := dependencySession(t, map[string]string{"a.ts": "import './b'", "b.ts": "import './c'", "c.ts": "import './a'", "unused.ts": "export {}"}, nil, Options{MaxDocuments: 2})
	g, r, err := s.Analyze(t.Context(), analysis.Request{Roots: []analysis.Root{analysis.DocumentRoot("a.ts")}, Goal: analysis.Dependencies})
	if !errors.Is(err, ErrBuildBudget) || g == nil || r.Status != analysis.Partial || !slices.Equal(src.reads, []string{"a.ts", "b.ts"}) || !slices.Equal(r.Pending, []string{"c.ts"}) {
		t.Fatalf("reads=%v pending=%v err=%v", src.reads, r.Pending, err)
	}
}

// +case=The last publication survives a read failure in the second wave of
// the following batch. The uncommitted importer remains pending too.
// +link=component://docs/analysis.md#按静态导入补充文档
func TestSessionDiscoveredReadFailure(t *testing.T) {
	s, src := dependencySession(t, map[string]string{"a.ts": "import './b'", "b.ts": "import './c'", "c.ts": "export {}"}, nil, Options{})
	delete(src.files, "c.ts")
	var first *graph.Graph
	g, r, err := s.Stream(t.Context(), analysis.Request{Roots: []analysis.Root{analysis.DocumentRoot("a.ts")}, Goal: analysis.Dependencies}, func(graph *graph.Graph, report analysis.Report) {
		if first != nil || !slices.Equal(report.Pending, []string{"b.ts"}) {
			t.Fatalf("unexpected publication: %v", report.Pending)
		}
		first = graph
	})
	if !errors.Is(err, fs.ErrNotExist) || g == nil || g != first || r.Status != analysis.Partial || !slices.Equal(r.Documents, []string{"a.ts"}) || !slices.Equal(r.Pending, []string{"b.ts", "c.ts"}) {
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
	g, r, err := s.Analyze(t.Context(), analysis.Request{Roots: []analysis.Root{analysis.DocumentRoot("app/main.ts"), analysis.DocumentRoot("lib/package.json")}, Goal: analysis.Dependencies})
	if err != nil || r.Status != analysis.Complete || !slices.Equal(src.reads, []string{"app/main.ts", "lib/package.json", "lib/index.ts"}) {
		t.Fatalf("reads=%v err=%v", src.reads, err)
	}
	run := g.Find("app/main.ts", pkg.Function, "run")
	if len(run) != 1 || len(g.RelationsFrom(run[0].ID, pkg.Calls)) != 1 {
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
	_, r, err := s.Analyze(t.Context(), analysis.Request{Roots: []analysis.Root{analysis.DocumentRoot("main.go")}, Goal: analysis.Dependencies})
	if err != nil || r.Status != analysis.Complete || !slices.Equal(src.reads, []string{"main.go", "go.mod", "nested/go.mod"}) {
		t.Fatalf("reads=%v err=%v", src.reads, err)
	}
}

func TestSessionLinkBoundaryAcrossBatches(t *testing.T) {
	for _, names := range [][]string{{"pkg", "pkg/a.ts"}, {"pkg/a.ts", "pkg"}} {
		s, src := dependencySession(t, map[string]string{"pkg": "", "pkg/a.ts": "export {}"}, nil, Options{})
		src.files["pkg"] = Document{Path: "pkg", Symlink: "other"}
		g, r, err := s.Analyze(t.Context(), analysis.Request{Roots: []analysis.Root{analysis.DocumentRoot(names[0]), analysis.DocumentRoot(names[1])}})
		if err == nil || g == nil || r.Status != analysis.Partial || !slices.Equal(r.Pending, names[1:]) {
			t.Fatalf("%v: pending=%v err=%v", names, r.Pending, err)
		}
	}
}

// +case=Compiler feedback distinguishes unresolved sites within one importer.
// An alternative for an already resolved import remains eligible.
// +link=component://docs/scheduler.md#根据导入事实调度
func TestSessionImportFeedback(t *testing.T) {
	files := map[string]string{
		"run.ts": "import './a'; import './z'",
		"a.js":   "export const a = 1",
		"a.ts":   "export const a = 2",
		"z.ts":   "export const z = 3",
	}
	for _, tc := range []struct {
		level analysis.Level
		first string
	}{{analysis.O0, "a.ts"}, {analysis.O1, "z.ts"}, {analysis.O2, "z.ts"}} {
		t.Run(string(tc.level), func(t *testing.T) {
			s, src := dependencySession(t, files, nil, Options{})
			_, r, err := s.Stream(t.Context(), analysis.Request{
				Roots: []analysis.Root{analysis.DocumentRoot("run.ts"), analysis.DocumentRoot("a.js")},
				Goal:  analysis.Dependencies, InitialBatchSize: 2, Level: tc.level,
			}, func(_ *graph.Graph, r analysis.Report) {
				if r.Status == analysis.Partial && (len(r.Pending) != 2 || r.Pending[0] != tc.first) {
					t.Fatalf("pending=%v diagnostics=%v", r.Pending, r.Diagnostics)
				}
			})
			if err != nil || r.Status != analysis.Complete || len(src.reads) != 4 || src.reads[2] != tc.first {
				t.Fatalf("reads=%v err=%v", src.reads, err)
			}
		})
	}
}

// +case=Additional import sites reprioritize an existing candidate within
// the document budget. Each input remains eligible only once.
// +link=component://docs/scheduler.md#根据导入事实调度
func TestSessionImportRescore(t *testing.T) {
	files := map[string]string{
		"run.ts": "import './z'; import './c'; import './b'; import './a'",
		"a.ts":   "import './z'",
		"b.ts":   "export {}",
		"c.ts":   "export {}",
		"z.ts":   "export {}",
	}
	s, src := dependencySession(t, files, nil, Options{MaxDocuments: 4})
	_, r, err := s.Analyze(t.Context(), analysis.Request{Roots: []analysis.Root{analysis.DocumentRoot("run.ts")}, Goal: analysis.Dependencies})
	if !errors.Is(err, ErrBuildBudget) || r.Status != analysis.Partial || !slices.Equal(src.reads, []string{"run.ts", "a.ts", "b.ts", "z.ts"}) || !slices.Equal(r.Pending, []string{"c.ts"}) {
		t.Fatalf("reads=%v pending=%v err=%v", src.reads, r.Pending, err)
	}
}

// +case=An explicit root stays ahead of prerequisites. A missing mapping
// can defer discovery, but must not discard an earlier import.
// +link=component://docs/scheduler.md#根据导入事实调度
func TestSessionDeferredImport(t *testing.T) {
	files := map[string]string{
		"app/run.ts":        "import {load} from './data'; export function run(){load()}",
		"app/tsconfig.json": "{}",
		"app/data.ts":       "export function load(){}",
		"lib/root.ts":       "import './a'",
		"lib/a.ts":          "export {}",
	}
	s, src := dependencySession(t, files, nil, Options{})
	_, r, err := s.Stream(t.Context(), analysis.Request{
		Roots: []analysis.Root{analysis.DocumentRoot("app/run.ts"), analysis.DocumentRoot("lib/root.ts")}, Goal: analysis.Dependencies,
	}, func(_ *graph.Graph, r analysis.Report) {
		if r.Materials.Submitted == 1 && !slices.Equal(r.Pending, []string{"lib/root.ts", "app/tsconfig.json"}) {
			t.Fatalf("waiting for configuration: %v", r.Pending)
		}
	})
	want := []string{"app/run.ts", "lib/root.ts", "app/tsconfig.json", "app/data.ts", "lib/a.ts"}
	if err != nil || r.Status != analysis.Complete || !slices.Equal(src.reads, want) {
		t.Fatalf("reads=%v pending=%v err=%v", src.reads, r.Pending, err)
	}
}

func TestSessionComponentPriority(t *testing.T) {
	files := map[string]string{
		"z/run.ts": "import {a} from '../a/api'; import {z} from './api'; export function run(){a(); z()}",
		"a/api.ts": "export function a(){}",
		"z/api.ts": "export function z(){}",
	}
	components := []pkg.Component{{Root: "a"}, {Root: "z"}}
	s, src := dependencySession(t, files, components, Options{})
	g, r, err := s.Analyze(t.Context(), analysis.Request{Roots: []analysis.Root{analysis.DocumentRoot("z/run.ts")}, Goal: analysis.Dependencies})
	if err != nil || r.Status != analysis.Complete || !slices.Equal(src.reads, []string{"z/run.ts", "z/api.ts", "a/api.ts"}) {
		t.Fatalf("reads=%v pending=%v err=%v", src.reads, r.Pending, err)
	}
	full, _, err := s.Analyze(t.Context(), analysis.Request{Goal: analysis.All})
	if err != nil || !reflect.DeepEqual(g.Nodes(), full.Nodes()) || !reflect.DeepEqual(g.Relations(), full.Relations()) {
		t.Fatalf("component priority changed graph: %v", err)
	}
}

// +case=Feedback marks only static specifiers without a module target.
// Dynamic paths, known external packages and missing named exports cannot
// promote an unrelated document. Public diagnostics still describe each gap.
// +link=component://docs/scheduler.md#根据导入事实调度
func TestMissingImportFeedback(t *testing.T) {
	for _, tc := range []struct {
		path, source, missing string
		extra                 []Document
	}{
		{"app.go", "package app\nimport _ \"example.org/app/missing\"\nimport _ \"os\"\n", "example.org/app/missing",
			[]Document{{Path: "go.mod", Content: []byte("module example.org/app\n")}}},
		{"app.py", "from .missing import run\nimport os\n", "missing.run",
			[]Document{{Path: "pyproject.toml", Content: []byte("[project]\nname = 'app'\n")}}},
		{"app.ts", "import './missing'; import 'node:path'; import { absent } from './lib'; function load(path:string){return import(path)}", "./missing",
			[]Document{{Path: "package.json", Content: []byte(`{"name":"app"}`)}, {Path: "lib.ts", Content: []byte("export const present = 1")}}},
	} {
		t.Run(tc.path, func(t *testing.T) {
			b, err := NewBatch("imports", Options{Level: analysis.O1})
			if err != nil {
				t.Fatal(err)
			}
			docs := append([]Document{{Path: tc.path, Content: []byte(tc.source)}}, tc.extra...)
			if err := b.stageBatch(t.Context(), docs); err != nil {
				t.Fatal(err)
			}
			solved, err := b.newCompilation(b.sources, b.failures).solve(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			missing := slices.Collect(solved.result.MissingModules())
			if !slices.Equal(missing, []ir.ImportID{{Path: tc.path, Ordinal: 0}}) {
				t.Fatalf("unexpected missing imports: %v", missing)
			}
			span := solved.result.Index.ModuleResolution(missing[0].Path, missing[0].Ordinal).Span
			out, err := solved.publish(t.Context())
			g := out.graph
			if err != nil {
				t.Fatal(err)
			}
			var static, dynamic, binding bool
			for _, d := range g.Report().Gaps() {
				switch d.Code {
				case "unresolved_import":
					if d.ImportFailure == "dynamic_specifier" {
						dynamic = true
						continue
					}
					if d.Location.Path != tc.path || d.Location.StartByte != span.Start || d.Message != tc.missing {
						t.Fatalf("diagnostic=%+v missing=%v", d, missing)
					}
					static = true
				case "unresolved_import_binding":
					binding = true
				}
			}
			if !static || tc.path == "app.ts" && (!dynamic || !binding) {
				t.Fatalf("missing=%v diagnostics=%+v", missing, g.Report().Gaps())
			}
		})
	}
}

// +case=The document and its imports exist before discovery. Only the
// compiler registers source items. Their locations survive later solves,
// while each publication keeps its own module decisions.
// +link=component://docs/engine.md#按批次执行分析
func TestDocumentBeforeDiscovery(t *testing.T) {
	ctx := t.Context()
	s, _ := dependencySession(t, map[string]string{
		"main.ts": "import {run} from './lib'; export function main(){run()}",
		"lib.ts":  "export function run(){}",
	}, nil, Options{Level: analysis.O1})
	b, err := s.config.newBatch()
	if err != nil {
		t.Fatal(err)
	}
	req := analysis.Request{Goal: analysis.Dependencies, Roots: []analysis.Root{analysis.DocumentRoot("main.ts")}}
	e, err := s.newEvaluator(ctx, req, b)
	if err != nil {
		t.Fatal(err)
	}
	names := e.schedule.Next(1)
	if err := e.stage(ctx, names); err != nil {
		t.Fatal(err)
	}
	x := b.sources.Index
	ref := ir.DocumentRef("main.ts")
	doc := x.Nodes[ref]
	if got := slices.Collect(b.sources.Scope.DocumentsIn(".")); !slices.Equal(got, []string{"main.ts"}) || x.Nodes[ir.DirectoryRef(".")].NodeKind != pkg.DirectoryNodeKind {
		t.Fatalf("candidate entered admitted directory: %v", got)
	}
	if len(x.Nodes) != 2 || doc.NodeKind != pkg.DocumentNodeKind || doc.Location == nil || len(x.Files[ref.Path].Imports) != 1 || len(x.Edges) != 0 {
		t.Fatalf("before discovery: nodes=%v edges=%v", x.Nodes, x.Edges)
	}
	if err := e.discover(ctx, names); err != nil {
		t.Fatal(err)
	}
	first, err := e.solve(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	symbol := ir.DeclarationRef(ref.Path, 0)
	loc := x.Nodes[symbol].Location
	if first.result.Index.Nodes[ref].Location != doc.Location || loc == nil || first.result.Index.Nodes[symbol].Location != loc {
		t.Fatal("the declaration pass did not retain the source declaration")
	}
	root := x.Roots[ref.Path]
	if len(x.Nodes) != 6 || len(x.Edges) != 8 || x.EvidenceCount != 8 || x.Nodes[root].NodeKind != pkg.Module || !slices.Equal(x.Namespace(root).Members("main"), []ir.Ref{symbol}) {
		t.Fatalf("unexpected source graph after solving: nodes=%d edges=%v", len(x.Nodes), x.Edges)
	}
	id, ok := x.EdgeID(ir.EdgeKey{Source: ref, Target: root, Kind: pkg.InNamespace, Path: ref.Path, Span: doc.Location.Span})
	if !ok {
		t.Fatal("missing document namespace")
	}
	proof := &x.Edges[id].Evidence[0]
	item := ir.ImportItemRef(ref.Path, 0, 0)
	site := x.Nodes[item]
	if site.Binding == nil || site.Binding.ModuleStatus() != ir.ModuleUnknown || site.Location == nil || site.Location != first.result.Index.Nodes[item].Location {
		t.Fatal("module lookup leaked into source or changed the import site")
	}
	export := ir.ExportItemRef(ref.Path, 0)
	if x.Nodes[export].Binding.LocalState != ir.NotApplicable || first.result.Index.Nodes[export].Binding.LocalState != ir.Bound {
		t.Fatal("the local export decision must belong to the solve alone")
	}
	if first.result.Index.Nodes[item].Binding.ModuleStatus() != ir.ModuleMissing {
		t.Fatal("missing module expected before lib.ts arrives")
	}
	names = e.schedule.Next(1)
	if !slices.Equal(names, []string{"lib.ts"}) {
		t.Fatalf("dependencies=%v", names)
	}
	if err := e.stage(ctx, names); err != nil {
		t.Fatal(err)
	}
	if _, ok := first.result.Index.Nodes[ir.DocumentRef("lib.ts")]; ok {
		t.Fatal("new document leaked into earlier solution")
	}
	var trace strings.Builder
	ctx = WithCompilerDebug(ctx, CompilerDebug{Trace: &trace, VerifyPhases: true})
	last, err := e.solve(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	line, _, _ := strings.Cut(trace.String(), "\n")
	if !strings.Contains(line, `pass="declarations"`) || !strings.Contains(line, "entities=+3 edges=+7") {
		t.Fatalf("expected only the new module, function and export: %s", line)
	}
	if x.Roots[ref.Path] != root || x.Nodes[symbol].Location != loc || &x.Edges[id].Evidence[0] != proof {
		t.Fatal("replaced a source declaration or its evidence")
	}
	if first.result.Index.Nodes[item].Binding.ModuleStatus() != ir.ModuleMissing || x.Nodes[item].Binding.ModuleStatus() != ir.ModuleResolved || x.Nodes[item].Location != site.Location {
		t.Fatal("shared a mutable import decision")
	}
	if last.result.Index != x || x.Nodes[ref].Location != doc.Location || x.Nodes[ir.DocumentRef("lib.ts")].NodeKind != pkg.DocumentNodeKind {
		t.Fatal("final solve lost admitted documents")
	}
}
