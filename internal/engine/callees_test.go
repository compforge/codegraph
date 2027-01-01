package engine

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/backend/graph"
	"github.com/compforge/codegraph/internal/compiler/pipeline"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=Selecting a declaration preserves local helper and factory evidence.
// A later request can use a different part of the same cached document.
// +link=component://docs/analysis.md#按声明查找直接调用
func TestSessionCallees(t *testing.T) {
	const main = `import { make } from './api'
import { send } from './network'
function factory() { return make() }
export function run() { factory().save() }
export function notify() { send() }`
	files := map[string]string{
		"main.ts": main, "api.ts": "export { make } from './model'",
		"model.ts":      "export class Item { save() {} } export function make() { return new Item() }",
		"network.ts":    "export function send(){}",
		"tsconfig.json": "{}",
	}
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		t.Run(string(level), func(t *testing.T) {
			s, src := dependencySession(t, files, nil, Options{Level: level})
			g, r, err := s.Analyze(t.Context(), analysis.Request{Goal: analysis.Callees, Roots: []analysis.Root{analysis.SymbolRoot("main.ts", strings.Index(main, "run()")+1)}})
			if err != nil || r.Status != analysis.Complete || !slices.Equal(src.reads, []string{"main.ts", "tsconfig.json", "api.ts", "model.ts"}) {
				t.Fatalf("reads=%v status=%s err=%v", src.reads, r.Status, err)
			}
			calls := g.RelationsFrom(r.SubjectID, pkg.Calls)
			if len(calls) != 2 {
				t.Fatalf("expected factory and save calls, got %+v", calls)
			}
			other, report, err := s.Analyze(t.Context(), analysis.Request{Goal: analysis.Callees, Roots: []analysis.Root{analysis.SymbolRoot("main.ts", strings.Index(main, "notify"))}})
			if err != nil || r.SubjectID == report.SubjectID || !slices.Equal(report.Documents, []string{"main.ts", "network.ts", "tsconfig.json"}) || len(other.RelationsFrom(report.SubjectID, pkg.Calls)) != 1 || !slices.Equal(src.reads[4:], []string{"network.ts"}) {
				t.Fatalf("second request: reads=%v docs=%v err=%v", src.reads, report.Documents, err)
			}
			full, _, err := s.Analyze(t.Context(), analysis.Request{Goal: analysis.All})
			if err != nil || !reflect.DeepEqual(calls, full.RelationsFrom(r.SubjectID, pkg.Calls)) {
				t.Fatalf("different factory calls: %v", err)
			}
		})
	}
}

func TestSessionCalleesValidation(t *testing.T) {
	const main = "export function goNow(){ return 1 }"
	s, src := dependencySession(t, map[string]string{"main.ts": main, "other.ts": "export {}"}, nil, Options{})
	roots := []analysis.Root{analysis.SymbolRoot("main.ts", strings.Index(main, "goNow"))}
	for _, req := range []analysis.Request{
		{Goal: analysis.Callees, Roots: roots, Level: analysis.O0},
		{Goal: analysis.Dependencies},
		{Goal: analysis.Dependencies, Roots: roots},
		{Goal: analysis.Callees, Roots: []analysis.Root{analysis.DocumentRoot("main.ts")}},
		{Goal: analysis.Callees, Roots: roots, Scope: analysis.Scope{Documents: []string{"other.ts"}}},
		{Goal: analysis.Callees, Roots: []analysis.Root{analysis.SymbolRoot("missing.ts", 0)}},
		{Goal: analysis.Callees, Roots: []analysis.Root{analysis.SymbolRoot("main.ts", -1)}},
	} {
		if g, _, err := s.Analyze(t.Context(), req); err == nil || g != nil || len(src.reads) > 0 {
			t.Fatalf("invalid request %+v reads=%v err=%v", req, src.reads, err)
		}
	}
	g, r, err := s.Analyze(t.Context(), analysis.Request{Goal: analysis.Callees, Roots: []analysis.Root{analysis.SymbolRoot("main.ts", strings.Index(main, "("))}})
	if err == nil || g != nil || r.Status != analysis.Failed || r.SubjectID != "" {
		t.Fatalf("matched outside declaration name: %+v err=%v", r, err)
	}
}

func TestSessionCalleesBudget(t *testing.T) {
	const main = "import {save} from './store'; import {send} from './net'; export function run(){save()} export function other(){send()}"
	files := map[string]string{"main.ts": main, "store.ts": "export function save(){}", "net.ts": "export function send(){}"}
	s, src := dependencySession(t, files, nil, Options{MaxDocuments: 1})
	g, r, err := s.Analyze(t.Context(), analysis.Request{Goal: analysis.Callees, Roots: []analysis.Root{analysis.SymbolRoot("main.ts", strings.Index(main, "run"))}})
	if !errors.Is(err, ErrBuildBudget) || g == nil || r.Status != analysis.Partial || r.SubjectID == "" || !slices.Equal(src.reads, []string{"main.ts"}) || !slices.Equal(r.Pending, []string{"store.ts"}) {
		t.Fatalf("reads=%v pending=%v status=%s err=%v", src.reads, r.Pending, r.Status, err)
	}
	if _, ok := g.Node(r.SubjectID); !ok {
		t.Fatal("missing subject in partial publication")
	}
}

func TestSessionCalleesConservativeImports(t *testing.T) {
	const main = "import './init'; import {run as start} from './lib'; import {a,b} from './extra'; export function run(){start()} export function other(){a()}"
	s, src := dependencySession(t, map[string]string{"main.ts": main, "init.ts": "export {}", "lib.ts": "export function run(){}", "extra.ts": "export function a(){} export function b(){}"}, nil, Options{})
	_, r, err := s.Analyze(t.Context(), analysis.Request{Goal: analysis.Callees, Roots: []analysis.Root{analysis.SymbolRoot("main.ts", strings.Index(main, "run()"))}})
	if err != nil || len(src.reads) != 4 || r.Status != analysis.Complete {
		t.Fatalf("lost side effect or missing binding: reads=%v err=%v", src.reads, err)
	}
}

// +case=A back edge needs a second root export, so dependencies held back
// by the original goal become necessary without reading the root twice.
// +link=component://docs/scheduler.md#按声明查找直接调用
func TestSessionCalleesCycle(t *testing.T) {
	const main = "import {work} from './work'; import {build} from './model'; export function start(){work()} export function factory(){return build()}"
	s, src := dependencySession(t, map[string]string{
		"main.ts":  main,
		"work.ts":  "import {factory} from './main'; export function work(){factory()}",
		"model.ts": "export function build(){}",
	}, nil, Options{})
	var first *graph.Graph
	_, r, err := s.Stream(t.Context(), analysis.Request{Goal: analysis.Callees, InitialBatchSize: 1, Roots: []analysis.Root{analysis.SymbolRoot("main.ts", strings.Index(main, "start"))}}, func(g *graph.Graph, r analysis.Report) {
		if first == nil {
			first = g
		}
	})
	if err != nil || r.Status != analysis.Complete || !slices.Equal(src.reads, []string{"main.ts", "work.ts", "model.ts"}) {
		t.Fatalf("reads=%v err=%v", src.reads, err)
	}
	var seen []string
	for _, d := range first.Report().Remarks.Analysis {
		if d.DeferredImport == "./model" {
			seen = append(seen, d.Code)
		}
	}
	if !slices.Equal(seen, []string{"unresolved_import_binding", "unresolved_import", "unresolved_call"}) || len(r.Gaps()) > 0 {
		t.Fatalf("first=%+v final=%+v", first.Report().Gaps(), r.Gaps())
	}
}

func TestSessionCalleesPackage(t *testing.T) {
	const main = "package demo\nimport \"example.org/demo/db\"\nfunc Run(){db.Save()}\n"
	s, src := dependencySession(t, map[string]string{
		"main.go":    main,
		"go.mod":     "module example.org/demo\n",
		"db/save.go": "package db\nfunc Save(){}\n",
		"other.go":   "package demo\nfunc Other(){}\n",
	}, nil, Options{})
	g, r, err := s.Analyze(t.Context(), analysis.Request{Goal: analysis.Callees, Roots: []analysis.Root{analysis.SymbolRoot("main.go", strings.Index(main, "Run"))}})
	if err != nil || r.Status != analysis.Complete || len(src.reads) != 4 || len(g.RelationsFrom(r.SubjectID, pkg.Calls)) != 1 {
		t.Fatalf("reads=%v err=%v", src.reads, err)
	}
}

func TestSessionCalleesShadowedImport(t *testing.T) {
	const main = `import {save} from './db'
import {send} from './net'
export function run(send: () => void) { save(); send() }
export function notify() { send() }`
	s, src := dependencySession(t, map[string]string{"main.ts": main, "db.ts": "export function save(){}", "net.ts": "export function send(){}"}, nil, Options{})
	g, r, err := s.Analyze(t.Context(), analysis.Request{Goal: analysis.Callees, Roots: []analysis.Root{analysis.SymbolRoot("main.ts", strings.Index(main, "run("))}})
	if err != nil || !slices.Equal(src.reads, []string{"main.ts", "db.ts"}) || len(g.RelationsFrom(r.SubjectID, pkg.Calls)) != 1 {
		t.Fatalf("shadowed name caused a spurious dependency: reads=%v err=%v", src.reads, err)
	}
	for _, d := range r.Gaps() {
		if d.DeferredImport != "" && d.Location.Line == 3 {
			t.Fatalf("shadowed parameter inherits import coverage: %+v", d)
		}
	}
}

// +case=With one slot after the root, resolve its direct call before a
// side-effect import. Full coverage must still include that import.
// +link=component://docs/scheduler.md#按声明查找直接调用
func TestSessionCalleesPriority(t *testing.T) {
	const namespace = "import './init'; import * as store from './store'; "
	const header = "package app\nimport _ \"example.org/demo/init\"\n"
	const pkgImport = header + "import \"example.org/demo/store\"\n"
	for _, tc := range []struct {
		name, entry, source string
		shadowed            bool
	}{
		{"same statement", "main.py", "import init, store\ndef run(): store.save()", false},
		{"named alias", "main.ts", "import './init'; import {save as write} from './store'; export function run(){write()}", false},
		{"namespace", "main.ts", namespace + "export function run(){store.save()}", false},
		{"package", "main.go", pkgImport + "func Run(){store.Save()}", false},
		{"package alias", "main.go", header + "import db \"example.org/demo/store\"\nfunc Run(){db.Save()}", false},
		{"shadowed namespace", "main.ts", namespace + "export function run(store: {save: () => void}){store.save()}", true},
		{"shadowed package", "main.go", pkgImport + "func Run(store struct{Save func()}){store.Save()}", true},
	} {
		root, init, store, module := "run(", "init.ts", "store.ts", ""
		files := map[string]string{tc.entry: tc.source}
		switch tc.entry {
		case "main.py":
			init, store = "init.py", "store.py"
			files[init], files[store] = "def other(): pass", "def save(): pass"
		case "main.go":
			root, init, store, module = "Run(", "init/x.go", "store/x.go", "example.org/demo"
			files[init], files[store] = "package initpkg", "package store\nfunc Save(){}"
		default:
			files[init], files[store] = "export {}", "export function save(){}"
		}
		req := analysis.Request{Goal: analysis.Callees, Roots: []analysis.Root{analysis.SymbolRoot(tc.entry, strings.Index(tc.source, root))}}
		next, pending, want := store, init, 1
		if tc.shadowed {
			next, pending, want = init, store, 0
		}
		for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
			t.Run(tc.name+"/"+string(level), func(t *testing.T) {
				opts := Options{Level: level, ModulePath: module, MaxDocuments: 2}
				s, src := dependencySession(t, files, nil, opts)
				g, r, err := s.Analyze(t.Context(), req)
				if !errors.Is(err, ErrBuildBudget) || r.Status != analysis.Partial || !slices.Equal(src.reads, []string{tc.entry, next}) || !slices.Equal(r.Pending, []string{pending}) {
					t.Fatalf("reads=%v pending=%v status=%s err=%v", src.reads, r.Pending, r.Status, err)
				}
				calls := g.RelationsFrom(r.SubjectID, pkg.Calls)
				if len(calls) != want {
					t.Fatalf("got %v, want %d calls", calls, want)
				}
				opts.MaxDocuments = 3
				all, _ := dependencySession(t, files, nil, opts)
				full, report, err := all.Analyze(t.Context(), req)
				if err != nil || report.Status != analysis.Complete || len(report.Documents) != 3 || !reflect.DeepEqual(calls, full.RelationsFrom(report.SubjectID, pkg.Calls)) {
					t.Fatalf("complete request: documents=%v status=%s err=%v", report.Documents, report.Status, err)
				}
			})
		}
	}
}

// +case=Both functions share one discovery group. Only the selected
// declaration's own missing calls can boost an import.
// +link=component://docs/scheduler.md#按声明查找直接调用
func TestCalleePriorityFollowsSubject(t *testing.T) {
	const main = "import {load} from './a'; import {save} from './z'; export function helper(){load()} export function run(){helper(); save()}"
	files := map[string]string{"main.ts": main, "a.ts": "export function load(){}", "z.ts": "export function save(){}"}
	for _, tc := range []struct {
		name string
		root analysis.Root
		goal analysis.Goal
		want string
	}{
		{"root", analysis.SymbolRoot("main.ts", strings.Index(main, "run()")), analysis.Callees, "z.ts"},
		{"helper", analysis.SymbolRoot("main.ts", strings.Index(main, "helper()")), analysis.Callees, "a.ts"},
		{"all dependencies", analysis.DocumentRoot("main.ts"), analysis.Dependencies, "a.ts"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, src := dependencySession(t, files, nil, Options{MaxDocuments: 2})
			_, report, err := s.Analyze(t.Context(), analysis.Request{Goal: tc.goal, Roots: []analysis.Root{tc.root}})
			if !errors.Is(err, ErrBuildBudget) || report.Status != analysis.Partial || len(report.Pending) != 1 || !slices.Equal(src.reads, []string{"main.ts", tc.want}) {
				t.Fatalf("reads=%v status=%v pending=%v err=%v", src.reads, report.Status, report.Pending, err)
			}
		})
	}
}

// +case=A named import can exclude a sibling re-export. Namespace
// calls can only promote a proven route. Ambiguous paths keep competing.
// +link=component://docs/scheduler.md#按声明查找直接调用
func TestCalleeReexportPriority(t *testing.T) {
	const named = "import './init'; import {save} from './api'; export function run(){save()}"
	const namespace = "import './init'; import * as api from './api'; export function run(){api.save()}"
	const reexport = "export {persist as save} from './store'"
	for _, tc := range []struct {
		name, main, api string
		reachable       bool
	}{
		{"named", named, reexport, true},
		{"namespace", namespace, reexport, true},
		// The hierarchy pass prepares outgoing rows before discovery.
		{"namespace with hierarchy", namespace + "; class Base {} class Child extends Base {}", reexport, true},
		{"local alias", named, "import {persist} from './store'; export {persist as save}", true},
		{"missing named export", named, "export {persist as commit} from './store'", false},
		{"other name", namespace, "export {persist as commit} from './store'", false},
		{"cycle", named, "export {save} from './api'; export {persist} from './store'", false},
		{"named via wildcard", named, "export * from './store'", false},
		{"wildcard", namespace, "export * from './store'", false},
		{"type only", namespace, "export type {persist as save} from './store'", false},
	} {
		files := map[string]string{
			"main.ts": tc.main, "init.ts": "export {}",
			"api.ts":   "export {log} from './audit'; " + tc.api,
			"audit.ts": "export function log(){}", "store.ts": "export function persist(){}",
		}
		req := analysis.Request{Goal: analysis.Callees, Roots: []analysis.Root{analysis.SymbolRoot("main.ts", strings.Index(tc.main, "run()"))}}
		for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
			t.Run(tc.name+"/"+string(level), func(t *testing.T) {
				s, src := dependencySession(t, files, nil, Options{Level: level, MaxDocuments: 4})
				g, r, err := s.Analyze(t.Context(), req)
				next, pending, want := "audit.ts", "store.ts", 0
				if tc.reachable {
					next, pending, want = "store.ts", "audit.ts", 1
				}
				if !slices.Equal(src.reads, []string{"main.ts", "api.ts", "init.ts", next}) {
					t.Fatalf("unexpected reads %v", src.reads)
				}
				if tc.main == named && tc.reachable {
					if err != nil || r.Status != analysis.Complete || len(r.Pending) != 0 {
						t.Fatalf("unrelated export still pending: %v status=%s err=%v", r.Pending, r.Status, err)
					}
				} else if !errors.Is(err, ErrBuildBudget) || r.Status != analysis.Partial || !slices.Equal(r.Pending, []string{pending}) {
					t.Fatalf("reads=%v pending=%v status=%s err=%v", src.reads, r.Pending, r.Status, err)
				}
				if calls := g.RelationsFrom(r.SubjectID, pkg.Calls); len(calls) != want {
					t.Fatalf("got %v, want %d calls", calls, want)
				}
			})
		}
	}
}

// +case=When re-exports compete for the last document, the current graph
// guides the next read without publishing the intermediate workset.
// +link=component://docs/engine.md#按批次执行分析
func TestCalleeReexportWithinBatch(t *testing.T) {
	const main = "import * as api from './api'; export function run(){api.save()}"
	files := map[string]string{
		"main.ts":  main,
		"api.ts":   "export {log} from './audit'; export {persist as save} from './store'",
		"store.ts": "export function persist(){}",
		"audit.ts": "export function log(){}",
	}
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		for _, tc := range []struct {
			name                    string
			budget, initial, solves int
			published               []int
		}{
			{"last slot", 3, 1, 3, []int{1, 3}},
			{"batch boundary", 3, 2, 2, []int{2, 3}},
			{"room for both", 4, 1, 3, []int{1, 3, 4}},
		} {
			t.Run(tc.name+"/"+string(level), func(t *testing.T) {
				s, src := dependencySession(t, files, nil, Options{Level: level, MaxDocuments: tc.budget})
				req := analysis.Request{Goal: analysis.Callees, InitialBatchSize: tc.initial, Roots: []analysis.Root{analysis.SymbolRoot("main.ts", strings.Index(main, "run()"))}}
				var published []int
				var solves, emissions int
				ctx := pipeline.WithStageObserver(t.Context(), func(stage string) {
					switch stage {
					case "preparation complete":
						solves++
					case "emission":
						emissions++
					}
				})
				g, r, err := s.Stream(ctx, req, func(_ *graph.Graph, report analysis.Report) {
					published = append(published, len(report.Documents))
				})
				if tc.budget == 3 {
					if !errors.Is(err, ErrBuildBudget) || r.Status != analysis.Partial || !slices.Equal(src.reads, []string{"main.ts", "api.ts", "store.ts"}) || !slices.Equal(r.Pending, []string{"audit.ts"}) {
						t.Fatalf("reads=%v pending=%v status=%s err=%v", src.reads, r.Pending, r.Status, err)
					}
				} else if err != nil || r.Status != analysis.Complete || len(r.Pending) != 0 || len(src.reads) != len(files) {
					t.Fatalf("reads=%v pending=%v status=%s err=%v", src.reads, r.Pending, r.Status, err)
				}
				if calls := g.RelationsFrom(r.SubjectID, pkg.Calls); len(calls) != 1 {
					t.Fatalf("calls=%v", calls)
				}
				if solves != tc.solves || emissions != len(tc.published) || !slices.Equal(published, tc.published) {
					t.Fatalf("solves=%d emissions=%d published=%v", solves, emissions, published)
				}
			})
		}
	}
}

// +case=Cancellation during a solve between reads preserves the last
// publication. The staged importer and both of its proposals stay pending.
// +link=component://docs/engine.md#按批次执行分析
func TestCalleeCancelWithinBatch(t *testing.T) {
	const main = "import * as api from './api'; export function run(){api.save()}"
	s, src := dependencySession(t, map[string]string{
		"main.ts":  main,
		"api.ts":   "export {log} from './audit'; export {persist as save} from './store'",
		"store.ts": "export function persist(){}",
		"audit.ts": "export function log(){}",
	}, nil, Options{Level: analysis.O1, MaxDocuments: 3})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctx = pipeline.WithStageObserver(ctx, func(stage string) {
		if stage == "preparation complete" && len(src.reads) == 2 {
			cancel()
		}
	})
	req := analysis.Request{Goal: analysis.Callees, Roots: []analysis.Root{analysis.SymbolRoot("main.ts", strings.Index(main, "run()"))}}
	var first *graph.Graph
	g, r, err := s.Stream(ctx, req, func(current *graph.Graph, _ analysis.Report) {
		if first != nil {
			t.Fatal("published an interrupted batch")
		}
		first = current
	})
	if !errors.Is(err, context.Canceled) || g == nil || g != first || r.Status != analysis.Partial || !slices.Equal(r.Documents, []string{"main.ts"}) || !slices.Equal(src.reads, []string{"main.ts", "api.ts"}) {
		t.Fatalf("reads=%v documents=%v status=%s err=%v", src.reads, r.Documents, r.Status, err)
	}
	slices.Sort(r.Pending)
	if !slices.Equal(r.Pending, []string{"api.ts", "audit.ts", "store.ts"}) {
		t.Fatalf("pending=%v", r.Pending)
	}
}

// +case=A nested caller connects its outer function to the selected
// declaration. File initialization remains relevant to either query.
// +link=component://docs/scheduler.md#按声明查找直接调用
func TestSessionCalleesLocalConnectivity(t *testing.T) {
	const main = `import { send } from './network'
import { load } from './config'
import { init } from './setup'
import { log } from './trace'
function run(callback: () => void) { callback() }
function caller() {
    function invoke(cb: () => void) { run(cb) }
    invoke(send)
}
const settings = load()
function boot() { init() }
boot()
function other() { log() }`
	s, _ := dependencySession(t, map[string]string{
		"main.ts":    main,
		"network.ts": "export function send() {}",
		"config.ts":  "export function load() { return {} }",
		"setup.ts":   "export function init() {}",
		"trace.ts":   "export function log() {}",
	}, nil, Options{})
	for _, tc := range []struct {
		name string
		want []string
	}{
		{"run", []string{"config.ts", "main.ts", "network.ts", "setup.ts"}},
		{"other", []string{"config.ts", "main.ts", "setup.ts", "trace.ts"}},
	} {
		root := analysis.SymbolRoot("main.ts", strings.Index(main, tc.name+"("))
		_, report, err := s.Analyze(t.Context(), analysis.Request{Goal: analysis.Callees, Roots: []analysis.Root{root}})
		if err != nil || report.Status != analysis.Complete || !slices.Equal(report.Documents, tc.want) {
			t.Fatalf("%s: documents=%v status=%s err=%v", tc.name, report.Documents, report.Status, err)
		}
	}
}

// +case=A second path reaches an already admitted barrel. Reopen its
// imports for the new name, then widen to all for namespace or explicit
// document roots. The same source is read only once.
// +link=component://docs/scheduler.md#按声明查找直接调用
func TestCalleeDemandJoin(t *testing.T) {
	const main = "import {write} from './api'; import {use} from './via'; export function run(){write(); use()}"
	for _, tc := range []struct {
		name, via     string
		explicit, all bool
	}{
		{"second export", "import {read} from './api'; export function use(){read()}", false, false},
		{"namespace", "import * as api from './api'; export function use(){api.read()}", false, true},
		{"explicit root", "import {read} from './api'; export function use(){read()}", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{
				"main.ts":  main,
				"api.ts":   "export {save as write} from './store'; export {load as read} from './query'; export {log} from './audit'",
				"store.ts": "export function save(){}",
				"query.ts": "export function load(){}",
				"audit.ts": "export function log(){}",
				"via.ts":   tc.via,
			}
			s, src := dependencySession(t, files, nil, Options{})
			roots := []analysis.Root{analysis.SymbolRoot("main.ts", strings.Index(main, "run()"))}
			if tc.explicit {
				roots = append(roots, analysis.DocumentRoot("api.ts"))
			}
			g, r, err := s.Analyze(t.Context(), analysis.Request{Goal: analysis.Callees, Roots: roots})
			if err != nil || r.Status != analysis.Complete || !slices.Contains(r.Documents, "query.ts") || slices.Contains(r.Documents, "audit.ts") != tc.all || len(src.reads) != len(r.Documents) {
				t.Fatalf("reads=%v compiled=%v status=%s err=%v", src.reads, r.Documents, r.Status, err)
			}
			all, _, err := s.Analyze(t.Context(), analysis.Request{Goal: analysis.All})
			if err != nil {
				t.Fatal(err)
			}
			want := all.RelationsFrom(r.SubjectID, pkg.Calls)
			if len(want) != 2 || !reflect.DeepEqual(g.RelationsFrom(r.SubjectID, pkg.Calls), want) {
				t.Fatalf("got %v want %v", g.RelationsFrom(r.SubjectID, pkg.Calls), want)
			}
		})
	}
}

// +case=The callback provider and initialization imports survive package
// filtering. A second explicit root restores ordinary dependency discovery.
// +link=component://docs/frontend/go.md#声明与组织
func TestSessionGoCalleePackage(t *testing.T) {
	const root = "package app\nfunc invoke(fn func()) { fn() }"
	files := map[string]string{
		"go.mod":    "module example.org/app\n",
		"invoke.go": root,
		"provide.go": `package app
import (
    cb "example.org/app/callback"
    setup "example.org/app/setup"
    side "example.org/app/side"
    extra "example.org/app/extra"
)
var value = setup.New()
func init() { side.Start() }
func Provide() { invoke(cb.Save) }
func Other() { extra.Notify() }
`,
		"callback/cb.go":  "package callback\nfunc Save(){}",
		"setup/new.go":    "package setup\nfunc New() int {return 1}",
		"side/start.go":   "package side\nfunc Start(){}",
		"extra/notify.go": "package extra\nfunc Notify(){}",
	}
	s, src := dependencySession(t, files, nil, Options{Level: analysis.O2})
	req := analysis.Request{Goal: analysis.Callees, Roots: []analysis.Root{analysis.SymbolRoot("invoke.go", strings.Index(root, "invoke"))}}
	g, r, err := s.Analyze(t.Context(), req)
	if err != nil || r.Status != analysis.Complete || !slices.Equal(r.Documents, []string{"callback/cb.go", "go.mod", "invoke.go", "provide.go", "setup/new.go", "side/start.go"}) || slices.Contains(src.reads, "extra/notify.go") {
		t.Fatalf("reads=%v docs=%v err=%v", src.reads, r.Documents, err)
	}
	calls := g.RelationsFrom(r.SubjectID, pkg.Calls)
	if len(calls) != 1 {
		t.Fatalf("callback not resolved: %+v", calls)
	}
	req.Roots = append(req.Roots, analysis.DocumentRoot("provide.go"))
	full, report, err := s.Analyze(t.Context(), req)
	if err != nil || !slices.Contains(report.Documents, "extra/notify.go") || !reflect.DeepEqual(calls, full.RelationsFrom(report.SubjectID, pkg.Calls)) {
		t.Fatalf("calls=%v docs=%v err=%v", calls, report.Documents, err)
	}
}

// +case=A candidate outside the request scope cannot explain a missing
// module. The same session can see it in a later, wider request.
// +link=component://docs/analysis.md#分析备注
func TestCalleesDeferredImportScope(t *testing.T) {
	const main = "import {save} from './db'; export function run(){} export function persist(){save()}"
	s, src := dependencySession(t, map[string]string{"main.ts": main, "db.ts": "export function save(){}"}, nil, Options{})
	req := analysis.Request{Goal: analysis.Callees, Roots: []analysis.Root{analysis.SymbolRoot("main.ts", strings.Index(main, "run()"))}}
	for _, visible := range []bool{false, true, false} {
		req.Scope.Documents = []string{"main.ts"}
		if visible {
			req.Scope.Documents = nil
		}
		_, r, err := s.Analyze(t.Context(), req)
		if err != nil || len(r.Gaps()) != 3 || slices.Contains(src.reads, "db.ts") {
			t.Fatalf("visible=%v reads=%v gaps=%+v err=%v", visible, src.reads, r.Gaps(), err)
		}
		if visible {
			if len(r.Remarks.Analysis) != 3 {
				t.Fatalf("expected deferred import, binding and call: %+v", r.Gaps())
			}
			for _, d := range r.Remarks.Analysis {
				if d.DeferredImport != "./db" {
					t.Fatal(d)
				}
			}
		} else if len(r.Diagnostics) != 3 || len(r.Remarks.Missed) != 0 || len(r.Remarks.Analysis) != 0 {
			t.Fatalf("unexpected classification: %+v", r.Gaps())
		}
	}
}

// +case=A component entry reaches an admitted library through a longer
// path. Its closure must survive a cycle back to the original symbol.
// +link=component://docs/scheduler.md#按声明查找直接调用
func TestCalleeComponentClosure(t *testing.T) {
	const main = "import {save} from './lib'; import {log} from './log'; export function run(){save()} export function other(){log()}"
	files := map[string]string{
		"main.ts":   main,
		"lib.ts":    "import {other} from './main'; export function save(){} export function reset(){other()}",
		"entry.ts":  "import {forward} from './via'; export function start(){forward()}",
		"via.ts":    "import {save} from './lib'; export function forward(){save()}",
		"log.ts":    "import {audit} from './audit'; export function log(){} export function check(){audit()}",
		"audit.ts":  "export function audit(){}",
		"unused.ts": "export function unused(){}",
	}
	s, src := dependencySession(t, files, []pkg.Component{{Root: ".", Entrypoints: []string{"entry.ts"}}}, Options{})
	subject := analysis.SymbolRoot("main.ts", strings.Index(main, "run()"))
	req := analysis.Request{Goal: analysis.Callees, Roots: []analysis.Root{subject, analysis.ComponentRoot(".")}, InitialBatchSize: 1}
	_, r, err := s.Analyze(t.Context(), req)
	want := []string{"audit.ts", "entry.ts", "lib.ts", "log.ts", "main.ts", "via.ts"}
	if err != nil || r.Status != analysis.Complete || !slices.Equal(r.Documents, want) || len(src.reads) != len(want) || slices.Index(src.reads, "lib.ts") >= slices.Index(src.reads, "via.ts") {
		t.Fatalf("reads=%v docs=%v status=%s err=%v", src.reads, r.Documents, r.Status, err)
	}

	req.Scope.Documents = want[1:]
	_, r, err = s.Analyze(t.Context(), req)
	if err != nil || !slices.Equal(r.Documents, want[1:]) {
		t.Fatalf("scoped docs=%v err=%v", r.Documents, err)
	}

	req.Scope = analysis.Scope{}
	req.Roots = []analysis.Root{subject}
	_, r, err = s.Analyze(t.Context(), req)
	if err != nil || !slices.Equal(r.Documents, []string{"lib.ts", "main.ts"}) {
		t.Fatalf("single root inherited closure: docs=%v err=%v", r.Documents, err)
	}
}
