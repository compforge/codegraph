package semantics_test

import (
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
)

// +case=Resolve each parameter at the declaration or type application that
// supplied it, even with a same-named local type or a method named map.
// +link=component://docs/analysis.md#上下文类型
func TestContextualSignatures(t *testing.T) {
	const model = `export class Item { save() {} }
export type Handler = (this: void, key: string, item: Item) => void`
	const api = `import { Item, Handler } from "./model"
export function visit(this: void, key: string, fn: Handler) {}
export class Store<T> {
  map(fn: (item: T) => void) {}
  handle(opts: { run: (item: Item) => void }) {}
  listen(fn: (item: Item) => void) {}
}
export function store(): Store<Item> { throw 0 }`
	const use = `import { store, visit as invoke } from "./api"
import type { Handler } from "./model"
import * as api from "./api"
class Item { save() {} }
const typed: Handler = (key, a) => a.save()
function build(): Handler { return (key, b) => b.save() }
export function run() {
  invoke("key", (key, c) => c.save())
  store().map(d => d.save())
  store().handle({ run: e => e.save() })
  store().listen(function(f) { f.save() })
  store().listen((g: Item) => g.save())
  api.visit("key", (key, i) => i.save())
  api.store().listen(j => j.save())
  const alias = invoke
  alias("key", function(this: void, key, h) { h.save() })
}`
	for _, path := range []string{"use.ts", "use.tsx"} {
		t.Run(path, func(t *testing.T) {
			g, report, err := cg.Build(t.Context(), "context", []cg.Document{
				{Path: "model.ts", Content: []byte(model)},
				{Path: "api.ts", Content: []byte(api)},
				{Path: path, Content: []byte(use)},
			}, cg.Options{Admission: cg.AnalysisAdmission()})
			if err != nil {
				t.Fatal(err)
			}
			want := map[int]string{}
			for _, name := range []string{"a", "b", "c", "d", "e", "f", "h", "i", "j"} {
				want[strings.Index(use, name+".save()")] = "model.ts"
			}
			want[strings.Index(use, "g.save()")] = path
			for _, r := range g.Relations() {
				if r.Kind != cg.Calls || r.Location.Path != path {
					continue
				}
				n, _ := g.Node(r.Target)
				if n.Name != "save" {
					continue
				}
				at := r.Location.StartByte
				if n.Location.Path != want[at] || n.QualifiedName != "Item.save" || r.Confidence != cg.Constrained {
					t.Errorf("unexpected call at %d to %s %s (%s)", at, n.Location.Path, n.QualifiedName, r.Confidence)
				}
				delete(want, at)
			}
			for at, target := range want {
				t.Errorf("missing %s -> %s, diagnostics: %d", use[at:at+8], target, len(report.Diagnostics))
			}
		})
	}
}

// +case=Unknown slots, ambiguous receivers and explicit types never fall
// back to a same-named declaration.
func TestContextualSignatureBoundaries(t *testing.T) {
	const src = `interface Item { label: string }
interface Left { visit(fn: (x: Item) => void): void }
interface Right { visit(fn: (x: unknown) => void): void }
function visit(fn: (x: Item) => void) {}
function overloaded(fn: (x: unknown) => void): void
function overloaded(fn: (x: Item) => void): void
function overloaded(fn: (x: Item) => void) {}
class Overloaded {
  visit(fn: (x: unknown) => void): void
  visit(fn: (x: Item) => void): void
  visit(fn: (x: Item) => void) {}
}
function second(key: string, fn: (x: Item) => void) {}
function many(...fns: ((x: Item) => void)[]) {}
function generic<T>(fn: (x: T) => void) {}
function run(side: Left | Right, args: any[]) {
  visit((a: unknown) => a.label)
  visit((...b) => b.label)
  visit((c, d) => d.label)
  visit(...args, e => e.label)
  many(f => f.label)
  generic(g => g.label)
  side.visit(h => h.label)
  unknown(i => i.label)
  second(...args, j => j.label)
  overloaded(k => k.label)
  new Overloaded().visit(l => l.label)
}`
	g, _, err := cg.Build(t.Context(), "boundaries", []cg.Document{{Path: "use.ts", Content: []byte(src)}}, cg.Options{Admission: cg.AnalysisAdmission()})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range g.Relations() {
		if r.Kind == cg.Reads || r.Kind == cg.BindsTo {
			if n, _ := g.Node(r.Target); n.Name == "label" {
				t.Errorf("unexpected %s at line %d to %s", r.Kind, r.Location.Line, n.QualifiedName)
			}
		}
	}
}

// +case=A type query carries the original generic signature through a callback
// and an array operation. Its operand is never invoked by the query.
// +link=component://docs/analysis.md#上下文类型
func TestTypeQueryContext(t *testing.T) {
	const model = `export interface Choice { name: string }
export async function choose<T extends Choice>(input: { choices: readonly T[] }) {
  return []
}
export function visit(this: void, key: string, item: Choice) {}
export interface visit { other: string }`
	const api = `import { choose } from "../model/options"
import type { visit as inspect } from "../model/options"
export function run(count: number, prompt: typeof choose = choose) {}
export type Handler = typeof inspect
export function listen(fn: Handler) {}
export function configure(opts: { handler: typeof inspect }) {}`
	const app = `import { run as start, listen, configure } from "../api/ui"
import type * as options from "../model/options"
interface Choice { name: number }
const callback: typeof options.visit = (key, a) => a.name
export function check() {
  start(1, async input => input.choices.map(choice => choice.name))
  listen((key, b) => b.name)
  configure({handler: (key, c) => c.name})
  listen((key, d: unknown) => d.name)
}
export async function load(path: string) {
  const {run} = await import("../api/ui")
  const {run: forward} = await import("../api/ui")
  const {run: unresolved} = await import(path)
  await run(1, async input => input.choices.map(first => first.name))
  forward(2, async input => input.choices.map(second => second.name))
  unresolved(3, async input => input.choices.map(third => third.name))
}`
	for _, level := range []cg.AnalysisLevel{cg.O1, cg.O2} {
		docs := []cg.Document{
			{Path: "app/use.tsx", Content: []byte(app)},
			{Path: "api/ui.ts", Content: []byte(api)},
			{Path: "model/options.ts", Content: []byte(model)},
		}
		g, _, err := cg.Build(t.Context(), "type-query", docs, cg.Options{Level: level, Admission: cg.AnalysisAdmission()})
		if err != nil {
			t.Fatal(err)
		}
		want := map[int]string{}
		for _, obj := range []string{"a", "choice", "b", "c", "first", "second"} {
			want[strings.Index(app, obj+".name")+len(obj)+1] = obj
		}
		runs := 0
		for _, r := range g.Relations() {
			n, _ := g.Node(r.Target)
			if r.Kind == cg.Calls && n.Name == "run" && n.Location.Path == "api/ui.ts" {
				runs++
			}
			if r.Kind == cg.Calls && n.Location.Path == "model/options.ts" {
				t.Errorf("%s invented call to %s", level, n.QualifiedName)
			}
			if r.Kind != cg.Reads || r.Location.Path != "app/use.tsx" || n.Name != "name" {
				continue
			}
			at := r.Location.StartByte
			if want[at] == "" || n.Location.Path != "model/options.ts" || n.QualifiedName != "Choice.name" || r.Confidence != cg.Constrained {
				t.Errorf("%s unexpected read at %d: %s %s %s", level, at, n.Location.Path, n.QualifiedName, r.Confidence)
			}
			if want[at] == "first" {
				checkDependencyEvidence(t, g, r.ID)
			}
			delete(want, at)
		}
		if runs != 3 {
			t.Errorf("%s got %d calls to run, want 3", level, runs)
		}
		if len(want) != 0 {
			t.Errorf("%s missing contextual reads %v", level, want)
		}
	}
}

// +case=The nearest value binding wins. An overload implementation, unknown
// operand or missing parameter slot cannot supply a contextual type.
// +link=component://docs/analysis.md#上下文类型
func TestTypeQueryBoundaries(t *testing.T) {
	const src = `interface Row { name: string }
function handle(row: Row) {}
function overloaded(x: Row): void
function overloaded(x: unknown): void
function overloaded(x: Row) {}
const direct: typeof handle = a => a.name
const arrow = (row: Row) => row.name
const fromArrow: typeof arrow = z => z.name
function shadow(handle: unknown) {
 const hidden: typeof handle = b => b.name
}
const ambiguous: typeof overloaded = c => c.name
const missing: typeof notHere = d => d.name
const extra: typeof handle = (x,e) => e.name
const array: (typeof handle)[] = f => f.name
const picked: Pick<typeof handle, "x"> = g => g.name`
	g, _, err := cg.Build(t.Context(), "query-boundaries", []cg.Document{{Path: "use.ts", Content: []byte(src)}}, cg.Options{Admission: cg.AnalysisAdmission()})
	if err != nil {
		t.Fatal(err)
	}
	want := map[int]bool{}
	for _, name := range []string{"a", "row", "z"} {
		want[strings.Index(src, name+".name")+len(name)+1] = true
	}
	for _, r := range g.Relations() {
		if r.Kind != cg.Reads {
			continue
		}
		if n, _ := g.Node(r.Target); n.Name == "name" {
			if !want[r.Location.StartByte] {
				t.Errorf("unexpected read at line %d", r.Location.Line)
			}
			delete(want, r.Location.StartByte)
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing reads: %v", want)
	}
}

// +case=Nested expected types flow through expression positions. The same
// generic wrapper may be specialized independently in two different contexts.
// +link=component://docs/analysis.md#上下文类型
func TestExpressionContext(t *testing.T) {
	const model = `export class Row { save(): string { return "" } }
export class Other { save(): string { return "" } }
export interface Spec<T> { run: (item: T) => string }
export interface Entry<T> { prepare(key: string, input: T): void }
export interface List<T> { entries: Spec<T>[] }
export interface Parent<T> { execute(value: T): void }
export interface Child extends Parent<Row> { name: string }
export interface Job<T> { run(key: string, value: T): string }
export interface JobSpec extends Job<Row> { name: string }`
	const api = `import { Row, Spec, Entry, Job } from "../model/items"
export function define<T>(config: Entry<T>) {}
export function wrap<T>(fn: (item: T) => string): (item: T) => string { return fn }
export function adapt<T>(fn: (key:string, item:T)=>string): Job<T>["run"] { return fn }
export function box<T>(fn: (item: T) => string): Spec<T> { return {run: fn} }
export function result<T>(fn: (item: T) => string): T { throw 0 }
export function fixed<T>(value:T, fn: (item:T) => string): T { return value }
export function pair<T>(fn:(item:T)=>string): (a:T,b:T)=>string {throw 0}
export function use(item: Spec<Row>) {}`
	const head = `import { Row, Other, List, Spec, Child, JobSpec } from "../model/items"
import { define, wrap, box, result, fixed, pair, use, adapt } from "../api/list"
export function run(flag:boolean) {
`
	for _, tc := range []struct {
		name, expr string
		want       []string
	}{
		{"explicit generic", `define<Row>({prepare: async (key,item) => item.save()})`, []string{"Row.save"}},
		{"nested", `const list:List<Row>={entries:[{run:item=>item.save()}]}`, []string{"Row.save"}},
		{"tuple", `const values:[Spec<Row>,Spec<Other>]=[{run: x=>x.save()}, {run:y=>y.save()}]`, []string{"Other.save", "Row.save"}},
		{"conditional", `const spec:Spec<Row>=flag ? ({run: a=>a.save()}) : {run:b=>''}`, []string{"Row.save"}},
		{"return", `const make:()=>Spec<Row>=()=>({run:x=>x.save()})`, []string{"Row.save"}},
		{"inherited", `const spec:Child={name:'', execute: x=>x.save()}`, []string{"Row.save"}},
		{"wrapper", `const a:Spec<Row>={run:wrap(x=>x.save())}; const b:Spec<Other>={run:wrap(y=>y.save())}`, []string{"Other.save", "Row.save"}},
		{"indexed signature", `const cfg:JobSpec={name:'',run:adapt((key,x)=>x.save())}`, []string{"Row.save"}},
		{"generic result", `use(box(x=>x.save()))`, []string{"Row.save"}},
		{"direct result", `const item: Row=result(x=>x.save())`, []string{"Row.save"}},
		{"explicit wins", `const item:Row=result<Other>(x=>x.save())`, []string{"Other.save"}},
		{"argument wins", `const item:Row=fixed(new Other(),x=>x.save())`, []string{"Other.save"}},
		{"unknown argument", `const a:Row=fixed(missing,x=>x.save())`, nil},
		{"unknown explicit", `const a:Row=result<Unknown>(x=>x.save())`, nil},
		{"typed nested", `const a:Spec<Row>={run:wrap((x:Other)=>x.save())}`, []string{"Other.save"}},
		{"unused result", `const a:Spec<Row>={run:wrap(x=>'')}`, nil},
		{"conflict", `const fn:(a:Row,b:Other)=>string=pair(x=>x.save())`, nil},
		{"no evidence", `const fn = wrap(x=>x.save())`, nil},
		{"spread", `const tuple:[Spec<Row>,Spec<Other>]=[...items,{run:x=>x.save()}]`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.expr+"\n}", tc.want) })
	}
}
