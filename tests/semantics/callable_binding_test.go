package semantics_test

import (
	"slices"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=An alias call and its result selector use the same cross-file function.
func TestCallableBinding(t *testing.T) {
	for _, tc := range []struct{ path, source, model, defs, function, method string }{
		{"app.ts", `import {fetch} from './barrel'
export function run() { const first = fetch; const load = (first); load().save() }`,
			"model.ts", `export class Item { save() {} }
export function fetchItem(): Item { return new Item() }`, "fetchItem", "Item.save"},
		{"app.tsx", `import {load} from './model'
export function run() { load().save() }`, "model.ts", `export class Item { save() {} }
function fetchItem(): Item { return new Item() }
export const load = fetchItem`, "fetchItem", "Item.save"},
		{"client.go", `package app
import lib "example.org/model"
func run() { load := lib.Make; _, item := load(); item.Save() }`, "model/model.go", `package model
type Item struct{}
func Make() (int, Item) { return 0, Item{} }
func (Item) Save() {}`, "Make", "Item.Save"},
		{"app.go", `package app
func run() { load := Make; load().Save() }`, "model.go", `package app
type Item struct{}
func Make() Item { return Item{} }
func (Item) Save() {}`, "Make", "Item.Save"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			docs := []cg.Document{{Path: tc.path, Content: []byte(tc.source)}, {Path: tc.model, Content: []byte(tc.defs)}}
			if tc.path == "app.ts" {
				docs = append(docs, cg.Document{Path: "barrel.ts", Content: []byte(`export {fetchItem as fetch} from './model'`)})
			}
			g, report, err := cg.Analyze(t.Context(), "aliases", docs, cg.Options{ModulePath: "example.org"})
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]bool{tc.function: true, tc.method: true}
			aliasRead := false
			for _, r := range g.Relations() {
				if r.Location.Path != tc.path {
					continue
				}
				if r.Kind == cg.Reads && r.Location.StartByte == strings.LastIndex(tc.source, "load") {
					n, _ := g.Node(r.Target)
					aliasRead = n.Name == "load" && n.Location.Path == tc.path
				}
				if r.Kind != cg.Calls {
					continue
				}
				target, _ := g.Node(r.Target)
				if target.QualifiedName == tc.function && (r.Confidence != cg.Constrained || len(r.Evidence) == 0 || r.Evidence[0].Basis != "callable_binding") {
					t.Errorf("alias lost evidence: %+v", r)
				}
				if target.Location.Path != tc.model || !want[target.QualifiedName] {
					t.Errorf("unexpected call %s %v", target.QualifiedName, r.Evidence)
				}
				delete(want, target.QualifiedName)
			}
			if tc.path == "app.ts" && !aliasRead {
				t.Error("missing lexical read of load")
			}
			if len(want) > 0 {
				t.Errorf("missing %v, diagnostics %+v", want, report.Gaps())
			}
		})
	}
}

// +case=Unknown writes, shadowed names, cycles and type-only imports do not prove a function target.
func TestUnknownCallable(t *testing.T) {
	src := `import type { fetchItem, Box } from './model'
function fetch() {}
function run(fetch: () => void) { const local = fetch; local() }
let mutable = fetch; mutable = unknown; mutable()
const first = second, second = first; second()
const missing = fetchItem; missing()
fetchItem(); new Box()`
	g, _, err := cg.Analyze(t.Context(), "unknown", []cg.Document{
		{Path: "app.tsx", Content: []byte(src)},
		{Path: "model.ts", Content: []byte("export function fetchItem() {} export class Box {}")},
	}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range g.Relations() {
		if r.Kind == cg.Calls && r.Location.Path == "app.tsx" {
			t.Errorf("unexpected call %s", src[r.Location.StartByte:r.Location.EndByte])
		}
	}
}

// +case=A returned function owns its calls and reads of typed results.
func TestClosureResultBinding(t *testing.T) {
	const src = "import { load } from './model'; export function run() { return () => load().title }"
	const model = "export interface Item {title: string} export function load(): Item { throw 0 }"
	g, _, err := cg.Analyze(t.Context(), "closure", []cg.Document{
		{Path: "app.ts", Content: []byte(src)}, {Path: "model.ts", Content: []byte(model)},
	}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var call, read bool
	for _, r := range g.Relations() {
		if r.Location.Path != "app.ts" {
			continue
		}
		target, _ := g.Node(r.Target)
		if r.Kind == cg.Calls && target.Name == "load" {
			call = true
		} else if r.Kind == cg.Reads && target.QualifiedName == "Item.title" {
			read = true
		} else {
			continue
		}
		if owner, _ := g.Node(r.Source); owner.QualifiedName != "run.=>" {
			t.Errorf("unexpected closure owner %s", owner.QualifiedName)
		}
	}
	if !call || !read {
		t.Fatalf("closure dependencies: call=%t read=%t", call, read)
	}
}

// +case=The grouped callee and its operands have distinct source sites.
// A signature can establish the result without identifying every implementation.
// +link=component://docs/compiler/analysis.md#方法值与调用签名
func TestTypeScriptComputedCalleeTargets(t *testing.T) {
	const api = `export class Row { save() {} }
export function load(): Row { return new Row() }
export function other(): Row { return new Row() }`
	const source = `import { load, other, Row } from "../lib/api"
export function run(flag: boolean, options: { pick?: () => Row }) {
    (flag ? load : other)().save();
    (options.pick ?? load)().save();
    (() => load())().save();
    (missing ?? load)();
}`
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		g, report, err := cg.Analyze(t.Context(), "computed", []cg.Document{
			{Path: "lib/api.ts", Content: []byte(api)},
			{Path: "app/main.ts", Content: []byte(source)},
		}, cg.Options{Level: level})
		if err != nil {
			t.Fatal(err)
		}
		var calls, gaps []string
		for _, edge := range g.Relations() {
			if edge.Location.Path != "app/main.ts" || edge.Kind != cg.Calls {
				continue
			}
			target, _ := g.Node(edge.Target)
			site := source[edge.Location.StartByte:edge.Location.EndByte]
			calls = append(calls, site+" -> "+target.QualifiedName)
			if target.Location.Path == "lib/api.ts" {
				checkDependencyEvidence(t, g, edge.ID)
			}
		}
		for _, d := range report.Gaps() {
			if d.Code == "dynamic_call" || d.Code == "unresolved_call" {
				gaps = append(gaps, source[d.Location.StartByte:d.Location.EndByte])
			}
		}
		want := []string{
			"(flag ? load : other)() -> load", "(flag ? load : other)() -> other",
			"(flag ? load : other)().save() -> Row.save", "(options.pick ?? load)().save() -> Row.save",
			"(() => load())() -> run.=>", "load() -> load", "(() => load())().save() -> Row.save",
		}
		slices.Sort(want)
		slices.Sort(calls)
		slices.Sort(gaps)
		if !slices.Equal(calls, want) || !slices.Equal(gaps, []string{"(missing ?? load)()", "(options.pick ?? load)()"}) {
			t.Errorf("%s calls %v, gaps %v", level, calls, gaps)
		}
	}
}

// +case=Dispatching an immediately invoked function must not turn the function body into receiver text.
// +link=component://docs/compiler/analysis.md#方法值与调用签名
func TestComputedCalleeSourceSite(t *testing.T) {
	const src = `export function run(client: Client) { (() => client.send())() }
class Client { send() {} }`
	doc := cg.Document{Path: "app.ts", Content: []byte(src)}
	b, report, err := buildTestBuilder(t.Context(), "callee", []cg.Document{doc}, cg.Options{Level: analysis.O2})
	if err != nil || len(report.Gaps()) != 0 {
		t.Fatal(err, report.Gaps())
	}
	facts, err := b.Extract(t.Context(), doc)
	if err != nil {
		t.Fatal(err)
	}
	if len(facts.Calls) != 2 {
		t.Fatal(facts.Calls)
	}
	for _, call := range facts.Calls {
		if call.Receiver != "" && call.Receiver != "client" {
			t.Errorf("unexpected source receiver %q", call.Receiver)
		}
	}
}

// +case=An implementation and its local copy have distinct lexical names.
// Both invocations must reach the same cross-document declaration, each with
// its own evidence in both aggregate levels. A namesake cannot replace it.
// +link=component://docs/compiler/pipeline.md#调用解析的证据
func TestDirectCallThroughCopy(t *testing.T) {
	for _, tc := range []struct{ ext, source, lib, direct, basis string }{
		{"go", `package app
import "example.org/lib"
func saved(){}
func Run(){lib.Work();saved:=lib.Work;saved()}`, "package lib;func Work(){}", "lib.Work()", "imported_function"},
		{"ts", `import {Work} from "../lib/jobs"
function saved(){}
export function Run(){Work();const saved=Work;saved()}`, "export function Work(){}", "Work()", "imported_binding"},
		{"js", `import {Work} from "../lib/jobs"
function saved(){}
export function Run(){Work();const saved=Work;saved()}`, "export function Work(){}", "Work()", "imported_binding"},
		{"py", "from lib.jobs import Work\ndef saved(): pass\ndef Run():\n    Work()\n    saved=Work\n    saved()\n", "def Work(): pass\n", "Work()", "imported_binding"},
	} {
		t.Run(tc.ext, func(t *testing.T) {
			app, lib := "app/main."+tc.ext, "lib/jobs."+tc.ext
			for _, level := range []analysis.Level{analysis.O0, analysis.O1, analysis.O2} {
				docs := []cg.Document{{Path: app, Content: []byte(tc.source)}, {Path: lib, Content: []byte(tc.lib)}}
				g, report, err := cg.Analyze(t.Context(), "copy", docs, cg.Options{ModulePath: "example.org", Level: level, Admission: cg.AnalysisAdmission()})
				if err != nil {
					t.Fatal(err)
				}
				want := map[string]string{}
				if level != analysis.O0 {
					want[tc.direct] = tc.basis
					want["saved()"] = "callable_binding"
				}
				for _, edge := range g.Relations() {
					if edge.Kind != cg.Calls || edge.Location.Path != app {
						continue
					}
					expr := tc.source[edge.Location.StartByte:edge.Location.EndByte]
					from, _ := g.Node(edge.Source)
					to, _ := g.Node(edge.Target)
					if from.Name != "Run" || to.Location.Path != lib || to.Name != "Work" || len(edge.Evidence) != 1 || edge.Evidence[0].Basis != want[expr] {
						t.Fatalf("%s: %s -> %s.%s %+v", level, expr, to.Location.Path, to.Name, edge)
					}
					if expr == "saved()" && edge.Confidence != cg.Constrained {
						t.Fatalf("copy: %+v", edge)
					}
					delete(want, expr)
					checkDependencyEvidence(t, g, edge.ID)
				}
				if len(want) > 0 {
					t.Fatalf("%s: missing %v, diagnostics %+v", level, want, report.Gaps())
				}
			}
		})
	}
}
