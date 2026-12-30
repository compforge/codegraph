package semantics_test

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

func TestModuleSymbolBindings(t *testing.T) {
	for _, tc := range []struct {
		name, path, source, libPath, lib string
		confidence                       codegraph.Confidence
	}{
		{"sdk_default", "app.js", "import run from './lib.js'; export function entry(){ return run(); }", "lib.js", "export /* public */ default function work() {} // trailing", codegraph.Exact},
		{"sdk_escape", "app.tsx", "import {work as run} from './l\\u0069b'; export function entry(){ return run(); }", "lib.ts", "export function work() {} // trailing", codegraph.Exact},
		{"ts_named", "app.ts", "import {work as run} from './lib';\nexport function entry(){ return run(); }", "lib.ts", "export function work() {}", codegraph.Exact},
		{"js_default", "app.js", "import run from './lib.js';\nexport function entry(){ return run(); }", "lib.js", "export default function work() {}", codegraph.Exact},
		{"ts_namespace", "app.ts", "import * as lib from './lib';\nexport function entry(){ return lib.work(); }", "lib.ts", "export function work() {}", codegraph.Exact},
		{"py_relative", "pkg/app.py", "from .lib import work as run\ndef entry():\n    return run()\n", "pkg/lib.py", "def work():\n    pass\n", codegraph.Exact},
		{"py_absolute", "app.py", "from lib import work as run\ndef entry():\n    return run()\n", "lib.py", "def work():\n    pass\n", codegraph.Constrained},
		{"py_namespace", "app.py", "import lib as helper\ndef entry():\n    return helper.work()\n", "lib.py", "def work():\n    pass\n", codegraph.Constrained},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, _, err := codegraph.Analyze(context.Background(), "bindings", []codegraph.Document{{Path: tc.path, Content: []byte(tc.source)}, {Path: tc.libPath, Content: []byte(tc.lib)}}, codegraph.Options{})
			if err != nil {
				t.Fatal(err)
			}
			for _, kind := range []string{"calls"} {
				rows := query(t, g, `MATCH (:Function {name:'entry'})-[r:`+kind+`]->(:Function {name:'work'}) RETURN r`, nil)
				if len(rows) != 1 || rows[0]["r"].(codegraph.Relation).Confidence != tc.confidence {
					t.Fatalf("%s: %v diagnostics=%+v", kind, rows, g.Report())
				}
			}
			if tc.name != "ts_namespace" && tc.name != "py_namespace" {
				rows := query(t, g, `MATCH (:Document)-[r:imports]->(:Function {name:'work'}) RETURN r`, nil)
				if len(rows) != 1 || rows[0]["r"].(codegraph.Relation).Confidence != tc.confidence {
					t.Fatal(rows)
				}
			}
		})
	}
}

func TestModuleReExportChains(t *testing.T) {
	for _, forward := range []string{
		"export {work as publicWork} from './lib';",
		"import {work as local} from './lib'; export {local as publicWork};",
		"export * from './middle';",
	} {
		t.Run(forward, func(t *testing.T) {
			g, _, err := codegraph.Analyze(context.Background(), "reexport", []codegraph.Document{
				{Path: "app.ts", Content: []byte("import {publicWork as run} from './barrel'; export function entry(){ return run(); }")},
				{Path: "barrel.ts", Content: []byte(forward)},
				{Path: "middle.ts", Content: []byte("export {work as publicWork} from './lib';")},
				{Path: "lib.ts", Content: []byte("export function work() {}")},
			}, codegraph.Options{})
			if err != nil {
				t.Fatal(err)
			}
			rows := query(t, g, `MATCH (:Function {name:'entry'})-[r:calls]->(:Function {name:'work'}) RETURN r`, nil)
			if len(rows) != 1 || rows[0]["r"].(codegraph.Relation).Confidence != codegraph.Exact {
				t.Fatal(rows, g.Report())
			}
		})
	}
}

func TestModuleBindingShadowingAndVisibility(t *testing.T) {
	for _, tc := range []struct{ path, source, libPath, lib string }{
		{"app.ts", "import {work as run} from './lib'; function entry(run: () => void){ run(); }", "lib.ts", "export function work() {}"},
		{"app.ts", "import * as lib from './lib'; function entry(lib: any){ lib.work(); }", "lib.ts", "export function work() {}"},
		{"pkg/app.py", "from .lib import work as run\ndef entry(run):\n    return run()\n", "pkg/lib.py", "def work():\n    pass\n"},
		{"app.ts", "import {work} from './lib'; function entry(){ work(); }", "lib.ts", "function work() {}"},
	} {
		t.Run(tc.source, func(t *testing.T) {
			g, _, err := codegraph.Analyze(context.Background(), "shadow", []codegraph.Document{{Path: tc.path, Content: []byte(tc.source)}, {Path: tc.libPath, Content: []byte(tc.lib)}}, codegraph.Options{})
			if err != nil {
				t.Fatal(err)
			}
			rows := query(t, g, `MATCH (:Function {name:'entry'})-[r]->(:Function {name:'work'}) RETURN r`, nil)
			if len(rows) != 0 {
				t.Fatal(rows)
			}
		})
	}
}

func TestModuleBindingCandidatesCyclesAndIncremental(t *testing.T) {
	ctx := context.Background()
	doc := codegraph.Document{Path: "app.ts", Content: []byte("import {work} from './lib'; function entry(){ work(); }")}
	g, report, err := buildTestBuilder(ctx, "batch", []codegraph.Document{doc}, codegraph.Options{})
	if err != nil || !hasDiagnostic(report, "unresolved_import_binding") {
		t.Fatal(report, err)
	}
	if err = g.AddDocuments(ctx, codegraph.Document{Path: "lib.ts", Content: []byte("export function work() {}")}, codegraph.Document{Path: "lib.js", Content: []byte("export function work() {}")}); err != nil {
		t.Fatal(err)
	}
	report, err = g.Wait(ctx)
	if err != nil || hasDiagnostic(report, "unresolved_import_binding") {
		t.Fatal(report, err)
	}
	rows := query(t, g.Result(), `MATCH (:Function {name:'entry'})-[r:calls]->(:Function {name:'work'}) RETURN r`, nil)
	if len(rows) != 2 {
		t.Fatal(rows)
	}
	for _, row := range rows {
		if row["r"].(codegraph.Relation).Confidence != codegraph.Constrained {
			t.Fatal(row)
		}
	}
	_, report, err = codegraph.Analyze(ctx, "cycle", []codegraph.Document{
		{Path: "app.ts", Content: []byte("import {work} from './a'; function entry(){ work(); }")},
		{Path: "a.ts", Content: []byte("export {work} from './b';")},
		{Path: "b.ts", Content: []byte("export {work} from './a';")},
	}, codegraph.Options{})
	if err != nil || !hasDiagnostic(report, "unresolved_import_binding") {
		t.Fatal(report, err)
	}
	limited, err := codegraph.NewBatch("budget", codegraph.Options{Resources: codegraph.ResourcePolicy{MaxRelations: 4}})
	if err != nil {
		t.Fatal(err)
	}
	if err = limited.AddDocuments(ctx, doc, codegraph.Document{Path: "lib.ts", Content: []byte("export function work() {}")}); err != nil {
		t.Fatal(err)
	}
	if _, err = limited.Wait(ctx); !errors.Is(err, codegraph.ErrBuildBudget) || len(limited.Result().Nodes()) != 0 {
		t.Fatal(err, limited.Result().Nodes())
	}
}

func TestImportBindingFactsDetached(t *testing.T) {
	ctx := context.Background()
	g, err := codegraph.NewBatch("facts", codegraph.Options{})
	if err != nil {
		t.Fatal(err)
	}
	doc := codegraph.Document{Path: "app.ts", Content: []byte("import dflt, {work as run} from './lib'; export {run as publicRun};")}
	facts, err := g.Extract(ctx, doc)
	if err != nil {
		t.Fatal(err)
	}
	if len(facts.Imports) != 1 || len(facts.Imports[0].Bindings) != 2 || facts.Exports["publicRun"] != "run" {
		t.Fatal(facts)
	}
	names := map[string]string{}
	for _, binding := range facts.Imports[0].Bindings {
		names[binding.Local] = binding.Name
	}
	if names["dflt"] != "default" || names["run"] != "work" {
		t.Fatal(names)
	}
	facts.Imports[0].Bindings[0].Local = "mutated"
	again, err := g.Extract(ctx, doc)
	if err != nil || again.Imports[0].Bindings[0].Local == "mutated" {
		t.Fatal(again, err)
	}
}

func TestExplicitExportOverridesStarAndPreservesNamespace(t *testing.T) {
	g, _, err := codegraph.Analyze(context.Background(), "override", []codegraph.Document{
		{Path: "app.ts", Content: []byte("import * as api from './barrel'; function entry(){ api.work(); }")},
		{Path: "barrel.ts", Content: []byte("export * from './lib'; export function work() {}")},
		{Path: "lib.ts", Content: []byte("export function work() {}")},
	}, codegraph.Options{})
	if err != nil {
		t.Fatal(err)
	}
	rows := query(t, g, `MATCH (:Function {name:'entry'})-[r:calls]->(target:Function) RETURN r,target`, nil)
	if len(rows) != 1 || rows[0]["target"].(codegraph.Node).Location.Path != "barrel.ts" || rows[0]["r"].(codegraph.Relation).Confidence != codegraph.Exact {
		t.Fatal(rows)
	}
	rows = query(t, g, `MATCH (:Function {name:'entry'})-[:reads]->(target:Module)<-[:declares]-(:Document {path:'barrel.ts'}) RETURN target`, nil)
	if len(rows) != 1 || rows[0]["target"].(codegraph.Node).Location != nil {
		t.Fatal(rows)
	}
}

func TestPythonConstrainedImportAndReExport(t *testing.T) {
	g, _, err := codegraph.Analyze(context.Background(), "python", []codegraph.Document{
		{Path: "pkg/app.py", Content: []byte("def entry():\n    from .barrel import public as run\n    return run()\ndef unrelated():\n    return run()\n")},
		{Path: "pkg/barrel.py", Content: []byte("from .lib import work as public\n")},
		{Path: "pkg/lib.py", Content: []byte("def work():\n    pass\n")},
	}, codegraph.Options{})
	if err != nil {
		t.Fatal(err)
	}
	rows := query(t, g, `MATCH (:Function {name:'entry'})-[r:calls]->(:Function {name:'work'}) RETURN r`, nil)
	if len(rows) != 1 {
		t.Fatal(rows, g.Report())
	}
	rows = query(t, g, `MATCH (:Function {name:'unrelated'})-[:calls]->(:Function {name:'work'}) RETURN 1`, nil)
	if len(rows) != 0 {
		t.Fatal(rows)
	}
}

func TestStarDoesNotForwardDefaultOrNamespaceMembers(t *testing.T) {
	for _, forward := range []string{"export * from './lib';", "export * as api from './lib';"} {
		g, report, err := codegraph.Analyze(context.Background(), "limits", []codegraph.Document{
			{Path: "app.ts", Content: []byte("import run from './barrel'; import {work} from './barrel'; function entry(){ run(); work(); }")},
			{Path: "barrel.ts", Content: []byte(forward)},
			{Path: "lib.ts", Content: []byte("export default function defaultWork() {} export function work() {}")},
		}, codegraph.Options{})
		if err != nil || !hasDiagnostic(report, "unresolved_import_binding") {
			t.Fatal(report, err)
		}
		rows := query(t, g, `MATCH (:Function {name:'entry'})-[:calls]->(:Function {name:'defaultWork'}) RETURN 1`, nil)
		if len(rows) != 0 {
			t.Fatal("star must not forward default", rows)
		}
		if forward == "export * as api from './lib';" {
			rows = query(t, g, `MATCH (:Function {name:'entry'})-[:calls]->(:Function {name:'work'}) RETURN 1`, nil)
			if len(rows) != 0 {
				t.Fatal("namespace export must not flatten members", rows)
			}
		}
	}
}

// +case=Bare relative directory imports use only the directory index, including the snapshot root and dotted directory names.
func TestDirectoryIndexImports(t *testing.T) {
	for _, tc := range []struct{ file, specifier, entry, decoy string }{
		{"app.ts", ".", "index.ts", "..ts"},
		{"child/view.js", "..", "index.js", "child/index.js"},
		{"pkg/view.ts", ".", "pkg/index.ts", "pkg.ts"},
		{"pkg/child/view.ts", "..", "pkg/index.ts", "pkg.ts"},
		{"v1.js/view.ts", ".", "v1.js/index.ts", "v1.ts"},
		{"pkg/view.ts", ".", "", "pkg.ts"},
		{"app.ts", "..", "", "index.ts"},
		{"app.ts", ".hidden", "", "index.ts"},
	} {
		t.Run(tc.file+"_"+tc.specifier+"_"+tc.entry, func(t *testing.T) {
			docs := []codegraph.Document{{Path: tc.file, Content: []byte("import { work } from '" + tc.specifier + "'; export function entry(){work()}")}}
			for _, name := range []string{tc.entry, tc.decoy} {
				if name != "" {
					docs = append(docs, codegraph.Document{Path: name, Content: []byte("export function work(){}")})
				}
			}
			g, _, err := codegraph.Analyze(t.Context(), "directory-import", docs, codegraph.Options{})
			if err != nil {
				t.Fatal(err)
			}
			rows := query(t, g, `MATCH (:Function {name:'entry'})-[r:calls]->(w:Function {name:'work'}) RETURN w.path AS target, r.confidence AS confidence`, nil)
			if tc.entry == "" {
				if len(rows) != 0 {
					t.Fatal("unexpected fallback", rows)
				}
				return
			}
			if len(rows) != 1 || rows[0]["target"] != tc.entry || rows[0]["confidence"] != "exact" {
				t.Fatalf("want %s, got %v", tc.entry, rows)
			}
		})
	}
}

// +case=An inline import selects its own export even with a same-named lexical binding and never introduces a bare name.
func TestInlineTypeImport(t *testing.T) {
	for _, ext := range []string{".ts", ".tsx"} {
		t.Run(ext, func(t *testing.T) {
			g, _, err := codegraph.Analyze(context.Background(), "inline", []codegraph.Document{
				{Path: "app/use" + ext, Content: []byte(`
					import type {Profile} from "../other";
					export function run<Profile>(p?: import("../lib").Profile) {}
					export function local(p: Profile) {}
					export function missing(p: import("../missing").Profile) {}
					export function unexported(p: import("../lib/types").Profile) {}
					export function read(p: readonly import("../lib/types").Item<string>[]) {}
					export function outside(p: Item<string>) {}
					export function nested(p: import("../lib").Models.Profile) {}
					export type Library = typeof import("../lib");
				`)},
				{Path: "lib/index.ts", Content: []byte(`export type {Account as Profile} from "./types";`)},
				{Path: "lib/types.ts", Content: []byte(`export interface Account {} export interface Item<T> {}`)},
				{Path: "other.ts", Content: []byte(`export interface Profile {}`)},
			}, codegraph.Options{})
			if err != nil {
				t.Fatal(err)
			}
			if !hasDiagnostic(g.Report(), "unsupported_import_qualifier") {
				t.Fatal("nested import qualifier was not reported")
			}
			for _, match := range []string{
				"(:Function {name:'run'})-[:uses_type]->(:Interface {name:'Account'})",
				"(:Function {name:'local'})-[:uses_type]->(:Interface {name:'Profile'})",
				"(:Function {name:'read'})-[:uses_type]->(:Interface {name:'Item'})",
				"(:Document {path:'app/use" + ext + "'})-[:depends_on]->(:Document {path:'lib/types.ts'})",
				"(:Directory {path:'app'})-[:depends_on]->(:Directory {path:'lib'})",
			} {
				if rows := query(t, g, "MATCH "+match+" RETURN 1 AS hit", nil); len(rows) != 1 {
					t.Fatalf("%s: %v diagnostics=%+v", match, rows, g.Report())
				}
			}
			for _, name := range []string{"outside", "missing", "unexported", "nested"} {
				if rows := query(t, g, "MATCH (:Function {name:'"+name+"'})-[:uses_type]->(target) RETURN target", nil); len(rows) != 0 {
					t.Fatalf("%s leaked a binding: %v", name, rows)
				}
			}
			rows := query(t, g, `MATCH (:TypeUse {name:'Profile'})-[:binds_to]->(i:Import) RETURN i`, nil)
			seen := map[string]string{}
			for _, row := range rows {
				b := row["i"].(codegraph.Node).Binding
				if b == nil || !b.TypeOnly || b.ImportedName != "Profile" {
					t.Fatal(row)
				}
				seen[b.Specifier] = b.LocalName
			}
			if len(rows) != 4 || !maps.Equal(seen, map[string]string{"../lib": "", "../missing": "", "../lib/types": "", "../other": "Profile"}) {
				t.Fatalf("import sites: %v", seen)
			}
		})
	}
}

// +case=An awaited module supplies the export at the destructuring key. Its local name can differ or shadow another declaration.
func TestDynamicImportBindings(t *testing.T) {
	const source = `export async function run() {
    const { start: launch } = await import("./index")
    const [, mod, { stop }] = await Promise.all([import("./other"), /* first */ import("./lib"), import("./other")])
    const { start, stop: finish } = mod
    return [start, launch, finish, stop]
}`
	for _, ext := range []string{".js", ".ts", ".tsx"} {
		t.Run(ext, func(t *testing.T) {
			g, report, err := codegraph.Analyze(t.Context(), "dynamic", []codegraph.Document{
				{Path: "use" + ext, Content: []byte(source)},
				{Path: "index.js", Content: []byte(`export { begin as start } from "./impl"`)},
				{Path: "impl.js", Content: []byte(`export function begin() {}`)},
				{Path: "lib.js", Content: []byte(`export function start() {} export function stop() {}`)},
				{Path: "other.js", Content: []byte(`export function start() {} export function stop() {}`)},
			}, codegraph.Options{Admission: codegraph.AnalysisAdmission()})
			if err != nil {
				t.Fatal(err)
			}
			want := map[int]string{
				strings.Index(source, "start: launch"): "impl.js/begin",
				strings.Index(source, "stop }"):        "other.js/stop",
				strings.Index(source, "start, stop"):   "lib.js/start",
				strings.Index(source, "stop: finish"):  "lib.js/stop",
			}
			for _, r := range g.Relations() {
				if r.Kind != codegraph.Reads || r.Location.Path != "use"+ext {
					continue
				}
				n, _ := g.Node(r.Target)
				if n.Location.Path == r.Location.Path {
					continue
				}
				at := r.Location.StartByte
				if got := n.Location.Path + "/" + n.Name; want[at] != got {
					t.Errorf("unexpected read at %d: %s", at, got)
				}
				delete(want, at)
			}
			if len(want) != 0 {
				t.Fatalf("missing reads %v, diagnostics %+v", want, report.Gaps())
			}
		})
	}
}

// +case=Only the direct, statically named selector on an awaited namespace
// binds an export. The selector must not create a local binding.
// +link=component://docs/frontend/javascript.md#模块绑定
func TestAwaitedImportMembers(t *testing.T) {
	const source = `function start() {}
export async function run(path, key) {
    const value = (await import("./api")).label;
    ((await (import("./api"))))["start"]();
    start();
    import("./api").start();
    (await import(path)).start();
    (await import("./api"))[key]();
    (await import("./api")).absent.start();
    return value
}`
	for _, ext := range []string{".js", ".ts", ".tsx"} {
		for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
			t.Run(ext+"/"+string(level), func(t *testing.T) {
				file := "use" + ext
				g, _, err := codegraph.Analyze(t.Context(), "awaited", []codegraph.Document{
					{Path: file, Content: []byte(source)},
					{Path: "api.js", Content: []byte(`export { begin as start, label } from "./lib"`)},
					{Path: "lib.js", Content: []byte(`export function begin() {} export const label = "ok"`)},
				}, codegraph.Options{Level: level})
				if err != nil {
					t.Fatal(err)
				}
				want := map[int]string{
					strings.Index(source, "label"):    "reads lib.js/label",
					strings.Index(source, "((await"):  "calls lib.js/begin",
					strings.Index(source, "start();"): "calls " + file + "/start",
				}
				for _, r := range g.Relations() {
					if r.Location.Path != file || r.Kind != codegraph.Calls && r.Kind != codegraph.Reads {
						continue
					}
					n, _ := g.Node(r.Target)
					if n.Name != "begin" && n.Name != "start" && n.Name != "label" {
						continue
					}
					at := r.Location.StartByte
					if got := string(r.Kind) + " " + n.Location.Path + "/" + n.Name; got != want[at] {
						t.Errorf("at %d: got %s, want %s", at, got, want[at])
					}
					delete(want, at)
				}
				if len(want) > 0 {
					t.Errorf("missing %v", want)
				}
			})
		}
	}
}

// +case=Type-only exports cannot be read or invoked on a runtime namespace.
// +link=component://docs/frontend/javascript.md#模块绑定
func TestAwaitedImportTypeOnly(t *testing.T) {
	g, _, err := codegraph.Analyze(t.Context(), "awaited", []codegraph.Document{
		{Path: "lib.ts", Content: []byte(`export function start() {}`)},
		{Path: "api.ts", Content: []byte(`export type { start } from "./lib"; export interface Token {}`)},
		{Path: "use.ts", Content: []byte(`export async function run() {
			(await import("./api")).start();
			return (await import("./api")).Token;
		}`)},
	}, codegraph.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range g.Relations() {
		if r.Location.Path == "use.ts" && (r.Kind == codegraph.Reads || r.Kind == codegraph.Calls) {
			t.Errorf("type-only export used as a value: %+v", r)
		}
	}
}

// +case=Unproven positions, shadowed names and mutable namespace aliases cannot identify an export.
func TestDynamicImportBoundaries(t *testing.T) {
	const source = `async function run(path, xs) {
    const { start: pending } = import("./lib")
    const { start: dynamic } = await import(path)
    const [, loose] = await Promise.all([...xs, import("./lib")])
    const { start: spread } = loose
    let mutable = await import("./lib")
    const { start: changed } = mutable
    const ns = await import("./lib")
    { const ns = {}; const { start: hidden } = ns }
    const { start: fallback = null } = ns
    const { start: valid } = ns
}
async function other(Promise) {
    const [mod] = await Promise.all([import("./lib")])
    const { start } = mod
}`
	g, _, err := codegraph.Analyze(t.Context(), "dynamic", []codegraph.Document{
		{Path: "use.ts", Content: []byte(source)},
		{Path: "lib.ts", Content: []byte("export function start() {}")},
	}, codegraph.Options{})
	if err != nil {
		t.Fatal(err)
	}
	hits := 0
	for _, r := range g.Relations() {
		if r.Location.Path == "use.ts" && r.Kind == codegraph.Reads {
			if n, _ := g.Node(r.Target); n.Name == "start" {
				if r.Location.StartByte != strings.Index(source, "start: valid") {
					t.Errorf("unproven export at %d", r.Location.StartByte)
				}
				hits++
			}
		}
	}
	if hits != 1 {
		t.Fatalf("got %d reads, want only the outer namespace", hits)
	}
}

// +case=A value and a type can share a public spelling through a cyclic barrel.
// +link=component://docs/compiler/README.md
func TestExportSpacesAcrossCycle(t *testing.T) {
	g, _, err := codegraph.Analyze(t.Context(), "exports", []codegraph.Document{
		{Path: "app.ts", Content: []byte("import {load} from './a'; export function run(arg:load){load().save(); return arg.title}")},
		{Path: "a.ts", Content: []byte("export * from './b'; export * from './model'")},
		{Path: "b.ts", Content: []byte("export * from './a'; export * from './model'")},
		{Path: "model.ts", Content: []byte("export interface load { title:string } export class Item { save(){} } function fetch():Item {return new Item()} export const load = fetch")},
	}, codegraph.Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]codegraph.RelationKind{"fetch": codegraph.Calls, "Item.save": codegraph.Calls, "load.title": codegraph.Reads}
	for _, r := range g.Relations() {
		if r.Location.Path != "app.ts" {
			continue
		}
		n, _ := g.Node(r.Target)
		if want[n.QualifiedName] == r.Kind && n.Location.Path == "model.ts" {
			delete(want, n.QualifiedName)
		}
	}
	if len(want) > 0 {
		t.Fatalf("missing %v", want)
	}
}

// +case=typeof resolves the value side of a public name even through a type-only import.
// +link=component://docs/compiler/README.md
func TestImportedTypeQuery(t *testing.T) {
	const src = "import type {load} from './lib'; export type Args = Parameters<typeof load>; export function bad(){ load() }"
	g, _, err := codegraph.Analyze(t.Context(), "type-query", []codegraph.Document{
		{Path: "lib.ts", Content: []byte("export interface load { id:string } export function load(id:string){}")},
		{Path: "app.ts", Content: []byte(src)},
	}, codegraph.Options{})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range g.Relations() {
		if r.Location.Path != "app.ts" {
			continue
		}
		if r.Kind == codegraph.Calls {
			t.Errorf("type-only import supplied a call: %+v", r)
		}
		if r.Kind != codegraph.UsesType || r.Location.StartByte != strings.Index(src, "load>") {
			continue
		}
		target, _ := g.Node(r.Target)
		if target.Kind != codegraph.Function || target.Name != "load" {
			t.Fatalf("wrong type query target: %+v", target)
		}
		found = true
	}
	if !found {
		t.Fatal("missing type query target")
	}
}

// +case=Python module variables remain valid annotation targets through a re-export.
func TestPythonAnnotationViaReExport(t *testing.T) {
	g, _, err := codegraph.Analyze(t.Context(), "annotation", []codegraph.Document{
		{Path: "pkg/model.py", Content: []byte("from typing import TypeVar\nT = TypeVar('T')\n")},
		{Path: "pkg/bridge.py", Content: []byte("from .model import T as Item\n")},
		{Path: "pkg/app.py", Content: []byte("from .bridge import Item\ndef use(value: Item):\n    return value\n")},
	}, codegraph.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range g.Relations() {
		if r.Location.Path == "pkg/app.py" && r.Kind == codegraph.UsesType {
			n, _ := g.Node(r.Target)
			if n.Name == "T" && n.Location.Path == "pkg/model.py" {
				return
			}
		}
	}
	t.Fatal("missing annotation reference to T")
}

// +case=The SDK preserves the type-only wildcard and its source token. The
// barrel forwards interface evidence without publishing a runtime function.
// +link=component://docs/frontend/javascript.md#模块绑定
func TestSDKTypeOnlyBarrel(t *testing.T) {
	const barrel = `// α🙂
export type /* forward */ * from './model';`
	g, _, err := codegraph.Analyze(t.Context(), "barrel", []codegraph.Document{
		{Path: "lib/model.ts", Content: []byte("export interface Item {} export function load() {}")},
		{Path: "lib/index.ts", Content: []byte(barrel)},
		{Path: "app/use.ts", Content: []byte("import {Item,load} from '../lib'; export function run(x: Item){load()}")},
	}, codegraph.Options{})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, n := range g.Nodes() {
		if n.Kind == codegraph.Export && n.Binding.Form == "wildcard" {
			if !n.Binding.TypeOnly || barrel[n.Location.StartByte:n.Location.EndByte] != "*" {
				t.Fatalf("unexpected wildcard %+v", n)
			}
			found = true
		}
	}
	if !found {
		t.Fatal("missing type wildcard")
	}
	for _, match := range []string{
		"(:Function {name:'run'})-[:uses_type]->(:Interface {name:'Item'})",
		"(:Document {path:'app/use.ts'})-[:depends_on]->(:Document {path:'lib/model.ts'})",
		"(:Directory {path:'app'})-[:depends_on]->(:Directory {path:'lib'})",
	} {
		if rows := query(t, g, "MATCH "+match+" RETURN 1 AS hit", nil); len(rows) != 1 {
			t.Errorf("missing %s", match)
		}
	}
	if rows := query(t, g, "MATCH (:Function {name:'run'})-[:calls]->(:Function {name:'load'}) RETURN 1 AS hit", nil); len(rows) != 0 {
		t.Error("type export supplied a value")
	}
}

// +case=A type-only path can name fields and methods without creating
// runtime calls. Each qualifier belongs to the original declaration.
// +link=component://docs/frontend/typescript.md#可见性与类型关系
func TestTypeQueryMembers(t *testing.T) {
	const model = `export interface Reader { open(): string; hint?: string }
export interface Library { reader: Reader }
export declare const library: Library`
	const use = `import type { lib } from "./api"
export type Open = ReturnType<typeof lib.reader.open>
export type Hint = typeof lib.reader.hint
export function invalid() { return lib.reader.open() }`
	docs := []codegraph.Document{
		{Path: "model.ts", Content: []byte(model)},
		{Path: "api.ts", Content: []byte(`export type {library as lib} from "./model"`)},
		{Path: "app.ts", Content: []byte(use)},
	}
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		g, _, err := codegraph.Analyze(t.Context(), "query", docs, codegraph.Options{Level: level})
		if err != nil {
			t.Fatal(err)
		}
		want := map[int]string{
			strings.Index(use, "reader.open"): "Library.reader",
			strings.Index(use, "reader.hint"): "Library.reader",
			strings.Index(use, "open>"):       "Reader.open",
			strings.Index(use, "hint"):        "Reader.hint",
		}
		for _, r := range g.Relations() {
			if r.Location.Path != "app.ts" {
				continue
			}
			if r.Kind == codegraph.Calls {
				t.Errorf("%s: type-only import supplied a call: %+v", level, r)
			}
			if r.Kind != codegraph.UsesType && r.Kind != codegraph.Reads {
				continue
			}
			target, _ := g.Node(r.Target)
			if target.Name != "reader" && target.Name != "open" && target.Name != "hint" {
				continue
			}
			at := r.Location.StartByte
			if r.Kind != codegraph.UsesType || target.Location.Path != "model.ts" || target.QualifiedName != want[at] {
				t.Errorf("%s: unexpected %s at %d to %s", level, r.Kind, at, target.QualifiedName)
			}
			delete(want, at)
		}
		if len(want) != 0 {
			t.Errorf("%s: missing type query members %v", level, want)
		}
	}
}
