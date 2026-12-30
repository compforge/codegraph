package semantics_test

import (
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=Resolve each parameter at the declaration or type application that
// supplied it, even with a same-named local type or a method named map.
// +link=component://docs/compiler/analysis.md#上下文类型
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
			g, report, err := cg.Analyze(t.Context(), "context", []cg.Document{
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
				t.Errorf("missing %s -> %s, diagnostics: %d", use[at:at+8], target, len(report.Gaps()))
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
function many(...fns: unknown[]) {}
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
  overloaded(({ label }) => label)
  new Overloaded().visit(l => l.label)
}
interface OptionalVisitor { visit?: (fn: (x: Item) => void) => void }
function optional(rows?: Item[], visitor?: OptionalVisitor, values?: any[]) {
  (rows?.map)(row => row.label)
  visitor?.visit(item => item.label)
  values?.map(value => value.label)
}`
	g, _, err := cg.Analyze(t.Context(), "boundaries", []cg.Document{{Path: "use.ts", Content: []byte(src)}}, cg.Options{Admission: cg.AnalysisAdmission()})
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
// +link=component://docs/compiler/analysis.md#上下文类型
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
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		docs := []cg.Document{
			{Path: "app/use.tsx", Content: []byte(app)},
			{Path: "api/ui.ts", Content: []byte(api)},
			{Path: "model/options.ts", Content: []byte(model)},
		}
		g, _, err := cg.Analyze(t.Context(), "type-query", docs, cg.Options{Level: level, Admission: cg.AnalysisAdmission()})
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
// +link=component://docs/compiler/analysis.md#上下文类型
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
	g, _, err := cg.Analyze(t.Context(), "query-boundaries", []cg.Document{{Path: "use.ts", Content: []byte(src)}}, cg.Options{Admission: cg.AnalysisAdmission()})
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
// +link=component://docs/compiler/analysis.md#上下文类型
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

// +case=The expected signature supplies positions across a fixed prefix
// and a rest parameter, including a parameter list projected from a method.
// +link=component://docs/compiler/analysis.md#形参位置与剩余参数
func TestContextualRestParameters(t *testing.T) {
	const model = `export class Row { save() {} }
export class Other { save() {} }
export interface Job<T> { run(key: string, rows: readonly T[]): void }
export interface Batch extends Job<Row> {}`
	const api = `import { Row, Other, Batch } from "../model/items"
export type Forward<E extends { run: (...args:any[]) => void }> = (...args: Parameters<E["run"]>) => void
export function register(options: { inspect: Forward<Batch> }) {}
export function configure(options: Omit<Batch,"run"> & { inspect: Forward<Batch> }) {}
export function listen(...args: [key:string, cb: (row:Row) => void]) {}
export function many(...fns: ((row: Row) => void)[]) {}
export function mixed(first: string, ...args: [Other, Row]) {}
export type List<T> = (key:string, ...rows:T[]) => void
export type Pair<T> = (...args:[unknown,T]) => void`
	const head = `import { Row, Other, Batch } from "../model/items"
import { register, configure, listen, many, mixed, List, Pair, Forward } from "../api/list"
export function check() {
`
	row, other := []string{"Row.save"}, []string{"Other.save"}
	for _, tc := range []struct {
		name, expr string
		want       []string
	}{
		{"tuple", `const f:(...args:[string,Row])=>void=(k,r)=>r.save()`, row},
		{"generic tuple", `const f:Pair<Row>=(k,r)=>r.save()`, row},
		{"uniform", `const f:List<Other>=(k,r,s)=>s.save()`, other},
		{"prefix", `const f:(v:Row,...args:Unknown)=>void=r=>r.save()`, row},
		{"after prefix", `const f:(v:Row,...args:[Other])=>void=(v,r)=>r.save()`, other},
		{"tuple call", `listen("k", r=>r.save())`, row},
		{"uniform call", `many(r=>r.save(), s=>s.save())`, []string{"Row.save", "Row.save"}},
		{"forward", `const f:Forward<Batch>=(k,rows)=>rows.map(r=>r.save())`, row},
		{"member", `register({ inspect:(k,rows)=>rows.map(r=>r.save()) })`, row},
		{"intersection", `configure({ inspect:(k,rows)=>rows.map(r=>r.save()) })`, row},
		{"query", `const f:typeof mixed=(k,o,r)=>r.save()`, row},
		{"tuple projection", `const f:(...args:Parameters<typeof mixed>)=>void=(k,o,r)=>o.save()`, other},
		{"array projection", `const f:(...args:Parameters<(...xs:Row[])=>void>)=>void=(a,b)=>b.save()`, row},
		{"rest binding", `const f:(a:string, r:Row)=>void=(...xs)=>xs[1].save()`, row},
		{"skip fixed", `const f:(a:string, r:Row)=>void=(k,...xs)=>xs[0].save()`, row},
		{"skip tuple", `const f:(a:string,...args:[Other,Row])=>void=(k,o,...xs)=>xs[0].save()`, row},
		{"skip uniform", `const f:List<Row>=(k,r,...xs)=>xs[0].save()`, row},
		{"explicit rest", `const f:Pair<Row>=(...xs:[unknown,Other])=>xs[1].save()`, other},
		{"forward rest binding", `register({inspect:(...xs)=>xs[1].map(r=>r.save())})`, row},
		{"rest not one value", `const f:(r:Row)=>void=(...xs)=>xs.save()`, nil},
		{"no prefix collapse", `const f:List<Row>=(...xs)=>xs[0].save()`, nil},
		{"uniform tail", `const f:List<Row>=(...xs)=>xs[5].save()`, row},
		{"unknown prefix", `const f:(a:unknown,...args:[Other,Row])=>void=(...xs)=>xs[2].save()`, row},
		{"named rest body", `function saveAll(...xs:Row[]) {xs[0].save()}`, row},
		{"overload", `function use(k:string,cb:(o:Other)=>void):void; function use(...args:[string,(r:Row)=>void]) {} use("k",r=>r.save())`, nil},
		{"unresolved rest", `const f:(k:Row,...args:Unknown)=>void=(k,r)=>r.save()`, nil},
		{"spread before", `listen(...values,r=>r.save())`, nil},
		{"explicit wins", `const f:Pair<Row>=(k,r:Other)=>r.save()`, other},
		{"invalid", `const f:(...args:Row)=>void=r=>r.save()`, nil},
		{"unknown slot", `const f:Pair<Row>=(k,r)=>k.save()`, nil},
		{"past end", `const f:Pair<Row>=(k,r,x)=>x.save()`, nil},
		{"cycle", `type Self=(...args:Parameters<Self>)=>void; const f:Self=r=>r.save()`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.expr+"\n}", tc.want) })
	}
}

// +case=An async factory supplies the expected type of its returned value.
// Assignment takes its contract from the target, independent of prior stores.
// +link=component://docs/compiler/analysis.md#上下文类型
func TestCallbackResultAndAssignmentContext(t *testing.T) {
	const model = `export class Row { save() {} }
export class Other { save() {} }
export type Handler<T> = (row:T) => void
export type Task<T> = Promise<Handler<T>>
export interface Factory<T> { build(): Task<T> }
export interface Hooks<T> { run: Handler<T>; nested: { run: Handler<T> } }`
	const api = `import { Row, Handler, Factory } from "../model/items"
export function register(factory: Factory<Row>) {}
export function create(build: () => Promise<Handler<Row>>) {}`
	const head = `import { Row, Other, Factory, Handler, Hooks, Task } from "../model/items"
import { register, create } from "../api/list"
export function run(hooks: Hooks<Row>, handler: Handler<Row>, flag:boolean, key:string){
`
	row := []string{"Row.save"}
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"async expression", "create(async () => x => x.save())", row},
		{"async return", "create(async function(){ return x => x.save() })", row},
		{"async method", "register({ async build(){ return x => x.save() } })", row},
		{"async property", "register({build: async () => async x => x.save()})", row},
		{"typed async property", "const f:Factory<Row>={build:async () => x => x.save()}", row},
		{"explicit alias", "async function make(): Task<Row> { return x => x.save() }", row},
		{"nested promises", "const f:()=>Promise<Promise<Handler<Row>>> = async () => x => x.save()", row},
		{"async object", "const f:()=>Promise<Hooks<Row>> = async () => ({run:x=>x.save(), nested:hooks.nested})", row},
		{"async array", "const f:()=>Promise<Handler<Row>[]> = async () => [x=>x.save()]", row},
		{"async conditional", "create(async () => flag ? (x => x.save()) : handler)", row},
		{"sync promise", "create(() => x => x.save())", nil},
		{"not an array item", "const f:()=>Promise<Handler<Row>[]> = async () => x=>x.save()", nil},
		{"explicit result", "create(async (): Task<Other> => x => x.save())", []string{"Other.save"}},
		{"explicit parameter", "create(async () => (x:Other) => x.save())", []string{"Other.save"}},
		{"missing contract", "const make = async () => x => x.save()", nil},
		{"assigned variable", "let fn:Handler<Row>; fn=x=>x.save()", row},
		{"assigned parameter", "handler=x=>x.save()", row},
		{"assigned member", "hooks.run=x=>x.save()", row},
		{"assigned nested member", "hooks.nested.run=x=>x.save()", row},
		{"assigned static member", "hooks['run']=x=>x.save()", row},
		{"assigned object", "hooks.nested={run:x=>x.save()}", row},
		{"assigned array", "let fns:Handler<Row>[]; fns=[x=>x.save()]", row},
		{"assigned factory", "let make:()=>Task<Row>; make=async()=>x=>x.save()", row},
		{"assigned annotated", "hooks.run=(x:Other)=>x.save()", []string{"Other.save"}},
		{"assigned shadowed", "{let handler:Handler<Other>; handler=x=>x.save()}", []string{"Other.save"}},
		{"assigned unknown", "let fn; fn=handler; fn=x=>x.save()", nil},
		{"assigned missing", "hooks.missing=x=>x.save()", nil},
		{"assigned computed", "hooks[key]=x=>x.save()", nil},
		{"assigned ambiguous", "let obj:Hooks<Row>|Hooks<Other>; obj.run=x=>x.save()", nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.body+"\n}", tc.want) })
	}
}

// +case=The bound supplies a literal's context while the literal supplies
// the inferred result. An explicit type argument owns both projections.
// +link=component://docs/compiler/analysis.md#上下文类型
func TestConstrainedLiteralContext(t *testing.T) {
	const model = `export class Row { save() {} }
export class Other { save() {} }
export interface Task<T> { run(row: T): void }
export interface Entry { tasks?: readonly Task<Row>[] }
export interface Group { rows: Row[] }`
	const api = `import { Task, Row, Entry, Group } from "../model/items"
export function list<const T extends readonly Entry[]>(items:T):T { return items }
export function use<T extends Task<Row>>(item:T):T { return item }
export function visit<T extends (group:Group)=>void>(fn:T) {}
export function attach<A,T extends Task<A>>(sample:A, task:T) {}
export function open<T>(task:T) {}
export class Registry<A> { add<T extends Task<A>>(task:T) {} set(value:A) {} }`
	const head = `import { Row, Other, Task } from "../model/items"
import { list, use, visit, attach, open, Registry } from "../api/list"
export function run(row:Row, other:Other, registry:Registry<Row>){
`
	row := []string{"Row.save"}
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"array", "list([{tasks:[{run:x=>x.save()}]}])", row},
		{"object", "use({run:x=>x.save()})", row},
		{"method", "use({run(x){ x.save() }})", row},
		{"callback", "visit(group=>group.rows.filter(x=>true).map(x=>x.save()))", row},
		{"sibling argument", "attach(row,{run:x=>x.save()})", row},
		{"receiver", "registry.add({run:x=>x.save()})", row},
		{"receiver slot", "new Registry<Task<Row>>().set({run:x=>x.save()})", row},
		{"unresolved explicit", "use<Missing>({run:x=>x.save()})", nil},
		{"explicit", "use<Task<Other>>({run:x=>x.save()})", []string{"Other.save"}},
		{"explicit parameter", "use({run:(x:Other)=>x.save()})", []string{"Other.save"}},
		{"actual result", "use({run:x=>x.save(),extra:other}).extra.save()", []string{"Other.save", "Row.save"}},
		{"unbounded", "open({run:x=>x.save()})", nil},
		{"missing sibling", "attach(missing(),{run:x=>x.save()})", nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.body+"\n}", tc.want) })
	}
}

// +case=Receiver information can arrive through an inline signature, a
// computed index or a modeled callback. Missing alternatives cannot borrow
// another branch's signature.
// +link=component://docs/compiler/analysis.md#上下文类型
func TestCallbackReceiverSources(t *testing.T) {
	const model = `export class Row {save() {}}
export class Other {save() {}}`
	const api = `import {Row, Other} from "../model/items"
export type {Row,Other}
export function client(): { list(): Row[]; visit(fn:(row: Row)=>void):void } {throw 0}
export function overloaded(): {list(x:number):Row[];list(x:string):Other[]} {throw 0}
export function fetch():Promise<Row> {throw 0}
export type Keys = "a" | "b"
export type By<K extends string> = Record<K, Row[]>
export function byName():Record<Keys,Row[]> {throw 0}
export function table():Record<"a"|"b",Row[]> {throw 0}
export function decode(raw:unknown):Row {throw 0}`
	const head = `import {Row, Other, client, overloaded, fetch, table, decode, byName, By, Keys} from "../api/list"
export async function run(key:"a"|"b", invalid:"a"|"c", input:Record<string,unknown>) {
`
	row, other := []string{"Row.save"}, []string{"Other.save"}
	for _, tc := range []struct {
		name, use string
		want      []string
	}{
		{"structural return", "client().list().map(x=>x.save())", row},
		{"structural parameter", "client().visit(x=>x.save())", row},
		{"ambiguous signature", "overloaded().list(1).map(x=>x.save())", nil},
		{"finite choice", "table()[key].map(x=>x.save())", row},
		{"aliased domain", "byName()[key].map(x=>x.save())", row},
		{"alias excludes alternative", "byName()[invalid].map(x=>x.save())", nil},
		{"generic domain", "const t:By<Keys>=missing; t[key].map(x=>x.save())", row},
		{"generic domain isolation", "const t:By<'a'>=missing; const u:By<'b'>=missing; t.b.map(x=>x.save())", nil},
		{"unknown domain", "const t:Record<Missing,Row[]>=missing; t.a.map(x=>x.save())", nil},
		{"open alias", "type K=string; const t:Record<K,Row>=missing; t.a.save()", row},
		{"partial domain", "type K='a'|Missing; const t:Record<K,Row>=missing; t.a.save()", nil},
		{"dynamic key", "const k:string=missing; byName()[k].map(x=>x.save())", nil},
		{"unknown enumeration", "const t:Record<Missing,Row>=missing; Object.values(t).map(x=>x.save())", nil},
		{"aliased enumeration", "const t:Record<Keys,Row>=missing; Object.values(t).map(x=>x.save())", row},
		{"missing alternative", "table()[invalid].map(x=>x.save())", nil},
		// The static union has two method declarations and no concrete
		// receiver sources. Narrowing the key selects just one declaration.
		{"different values", "const t:{a:Row,b:Other}=missing; t[key].save()", nil},
		{"first key", "const t:{a:Row,b:Other}=missing; if(key==='a') t[key].save()", row},
		{"second key", "const t:{a:Row,b:Other}=missing; if(key==='a') return; t[key].save()", other},
		{"guarded index", "const raw=input[key]; if(!Array.isArray(raw)) return;raw.map(x=>decode(x)).map(x=>x.save())", row},
		{"unguarded index", "input[key].map(x=>decode(x)).map(x=>x.save())", nil},
		{"fulfillment", "fetch().then(x=>x.save())", row},
		{"rejection", "fetch().then(x=>0,err=>err.save())", nil},
		{"inner array", "const p:Promise<Row[]>=missing; p.then(xs=>xs.map(x=>x.save()))", row},
		{"outer array", "const ps:Promise<Row>[]=missing; ps.then(x=>x.save())", nil},
		{"custom method", "const x:{then(f:(value:Other)=>void):void}=missing; x.then(v=>v.save())", other},
		{"explicit annotation", "fetch().then((x:Other)=>x.save())", other},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.use+"\n}", tc.want) })
	}
}

// +case=An inner method keeps its own type parameter. Outer bindings,
// named members and declared bounds remain usable inside the callback.
// +link=component://docs/compiler/analysis.md#上下文类型
func TestNestedMethodContext(t *testing.T) {
	const model = `export class Row {save() {}}
export class Other {save() {}}
export interface Box<T> { row:Row; value:T }
export interface Handler<T> {
  handle<U>(box:Box<U>, item:T):void
  bounded<U extends Row>(value:U):void
  shadow<T>(value:T):void
  overloaded<U>(value:Row):void
  overloaded<U>(value:Other):void
}`
	const api = `import {Row, Other, Handler} from "../model/items"
export type {Row, Other, Handler}
export function register(options:{handler:Handler<Other>}):void {}`
	const head = `import {Row, Other, Handler, register} from "../api/list"
export function run() {
`
	row, other := []string{"Row.save"}, []string{"Other.save"}
	for _, tc := range []struct {
		name, use string
		want      []string
	}{
		{"known member", "register({handler:{handle:async box=>box.row.save()}})", row},
		{"outer argument", "register({handler:{handle:(_,item)=>item.save()}})", other},
		{"nested pattern", "register({handler:{handle:({row})=>row.save()}})", row},
		{"bound", "register({handler:{bounded:x=>x.save()}})", row},
		{"unbound", "register({handler:{handle:box=>box.value.save()}})", nil},
		{"shadowing", "register({handler:{shadow:x=>x.save()}})", nil},
		{"overload", "register({handler:{overloaded:x=>x.save()}})", nil},
		{"explicit wins", "register({handler:{bounded:(x:Other)=>x.save()}})", other},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.use+"\n}", tc.want) })
	}
}

// +case=An intersection parameter can supply independent constraints
// for a callback on another constituent. All sources must agree.
// +link=component://docs/compiler/analysis.md#泛型实参推导
func TestIntersectionArgumentContext(t *testing.T) {
	const model = `export class Row {save() {}}
export class Other {save() {}}`
	const api = `import {Row, Other} from "../model/items"
export type {Row, Other}
interface Hooks<T> { value:T; visit:(input:T)=>void }
export function batch<T>(opts: Omit<Hooks<T>,"value"> & {items:readonly {value:T}[]}) {}
export function pair<T>(opts: {a:T} & {b:T} & {visit:(x:T)=>void}) {}
export function first<T>(opts:({a:T} & {b:number})[]):T {throw 0}
export function choose<T>(opts:{a:T} | {b:T}):T {throw 0}`
	const head = `import {Row, Other, batch, pair, first, choose} from "../api/list"
export function run(rows:Row[],row:Row,other:Other) {
`
	row := []string{"Row.save"}
	for _, tc := range []struct {
		name, use string
		want      []string
	}{
		{"mapped inputs", "batch({items:rows.map(value=>({value})),visit:x=>x.save()})", row},
		{"agree", "pair({a:row,b:row,visit:x=>x.save()})", row},
		{"conflict", "pair({a:row,b:other,visit:x=>x.save()})", nil},
		{"missing", "pair({a:row,b:missing,visit:x=>x.save()})", nil},
		{"explicit", "pair<Other>({a:row,b:row,visit:x=>x.save()})", []string{"Other.save"}},
		{"layers", "first([{a:row,b:1}]).save()", row},
		{"union", "choose({a:row,b:other}).save()", nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.use+"\n}", tc.want) })
	}
}

// +case=An outer contract contextualizes both alternatives. In its absence
// a fallback can read the left operand's type without reading the joined result.
// +link=component://docs/compiler/analysis.md#上下文类型
func TestFallbackContext(t *testing.T) {
	const model = `export class Row { save() {} }
export class Other { save() {} }`
	const api = `import { Row, Other } from '../model/items'
export interface Hooks<T> { visit: (item: T) => void }
export interface Options {
    visit?: (item: Row) => void
    choose?: (items: readonly Row[]) => Promise<Row | undefined>
    hooks?: Hooks<Row>
    list?: Hooks<Row>[]
}
export function install(fn: (item: Other) => void) {}
export function pick<T>(config: {items: readonly T[], recent?: readonly T[]}): Promise<T | undefined> { throw 0 }`
	const head = `import { Row, Other } from '../model/items'
import { Options, install, pick } from '../api/list'
export async function run(opts: Options, rows: Row[], flag: boolean) { `
	row, other := []string{"Row.save"}, []string{"Other.save"}
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"property", "const visit = opts.visit ?? (item => item.save())", row},
		{"name", "const visit = opts.visit; const run = visit || ((item) => item.save())", row},
		{"nested", "const hooks = opts.hooks ?? {visit: item => item.save()}", row},
		{"array", "const hooks = opts.list ?? [{visit(item) { item.save() }}]", row},
		{"generic result", "const item = await (opts.choose ?? (items => pick({items})))(rows); if (item) item.save()", row},
		{"nullish assignment", "opts.visit ??= item => item.save()", row},
		{"or assignment", "opts.hooks ||= {visit: item => item.save()}", row},
		{"and assignment", "opts.visit &&= item => item.save()", row},
		{"numeric assignment", "opts.visit += item => item.save()", nil},
		{"outer and", "const f: (item: Row) => void = flag && (item => item.save())", row},
		{"outer left", "install((item => item.save()) || opts.visit)", other},
		{"argument contract", "install(opts.visit ?? (item => item.save()))", other},
		{"annotation", "const f: (item: Other) => void = opts.visit || (item => item.save())", other},
		{"conditional", "const f = opts.visit ?? (flag ? (item => item.save()) : (() => {}))", row},
		{"typed callback", "const f = opts.visit ?? ((item: Other) => item.save())", other},
		{"unknown", "const f = missing ?? (item => item.save())", nil},
		{"unresolved contract", "const f: Missing = opts.visit ?? (item => item.save())", nil},
		{"short circuit", "const f = opts.visit && (item => item.save())", nil},
		{"no reverse inference", "const f = (item => item.save()) ?? opts.visit", nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.body+" }", tc.want) })
	}
}

// +case=Only a proven omission removes an optional inference source.
// A written key must agree even when the first field fully determines T.
// +link=component://docs/compiler/analysis.md#泛型实参推导
func TestOptionalInference(t *testing.T) {
	const model = `export class Row { save() {} }
export class Other { save() {} }`
	const api = `export interface Options<T> { main: T; extra?: T }
export function pick<T>(options: Options<T>): T { return options.main }
export function both<T>(options: { main: T; extra: T }): T { return options.main }`
	const head = `import { Row, Other } from '../model/items'
import { pick, both } from '../api/list'
export function run(main: Row, key: string) { `
	row := []string{"Row.save"}
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"omitted", "pick({main}).save()", row},
		{"same", "pick({main, extra: main}).save()", row},
		{"conflict", "pick({main, extra: new Other()}).save()", nil},
		{"pending", "pick({main, extra: missing}).save()", nil},
		{"spread", "pick({ ...unknown, main }).save()", nil},
		{"computed", "pick({[key]: new Other(), main}).save()", nil},
		{"alias", "const arg = {main}; pick(arg).save()", nil},
		{"required", "both({main}).save()", nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.body+" }", tc.want) })
	}
}

// +case=A type alias cannot hide the namespace in a qualified annotation.
// +link=component://docs/frontend/typescript.md#可见性与类型关系
func TestQualifiedAnnotationShadow(t *testing.T) {
	checkModelCalls(t, "export class Row { save() {} }", "export {}",
		`import type * as lib from '../model/items'
export function run() {
  type lib = unknown
  const item: lib.Row = raw
  item.save()
}`, []string{"Row.save"})
}

// +case=A local declared without an initializer may acquire a type before
// a query. Only stable reaching writes can supply a deferred parameter.
// +link=component://docs/compiler/analysis.md#闭包捕获
func TestTypeQueryLocalWrites(t *testing.T) {
	const model = `export class Row { save() {} }
export class Other { save() {} }`
	const api = `import {Row} from '../model/items'
export function load(): Row | undefined { throw 0 }`
	const head = `import {Row,Other} from '../model/items'
import {load} from '../api/list'
export function run(flag:boolean) {
`
	row := []string{"Row.save"}
	for _, tc := range []struct {
		name, use string
		want      []string
	}{
		{"callback", "let x; try{x=load()}catch{return}; const visit=(r:NonNullable<typeof x>)=>r.save()", row},
		{"alias", "let x; x=new Row(); type T = typeof x; const r:T=raw; r.save()", row},
		{"annotation", "let x; x=new Row(); const r:typeof x=raw; r.save()", row},
		{"later write", "let x; x=new Row(); const visit=(r:typeof x)=>r.save(); x=new Other()", nil},
		{"no seed", "let x; const visit=(r:typeof x)=>r.save()", nil},
		{"unbound branch", "let x; if(flag)x=new Row(); const visit=(r:typeof x)=>r.save()", nil},
		{"shadow", "let x; x=new Row(); const visit=(x:unknown,r:typeof x)=>r.save()", nil},
		{"written type", "let x: Other; x=new Row(); const visit=(r:typeof x)=>r.save()", []string{"Other.save"}},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.use+"\n}", tc.want) })
	}
}

// +case=Async chains preserve, replace or adopt a result only when the
// selected signature supplies all sources of a successful value.
// +link=component://docs/frontend/typescript.md#标准库类型模型
func TestPromiseResultFlow(t *testing.T) {
	const model = `export class Row {save(){}}
export class Other {save(){}}`
	const api = `import {Row,Other} from "../model/items"
export function load():Promise<Row>{throw 0}
export function convert(row:Row):Promise<Other>{throw 0}
export class Custom {finally():Other {return new Other()}}
export class Thenable {save(){} then(){} }`
	const head = `import {Row,Other} from "../model/items"
import {load,convert,Custom,Thenable} from "../api/list"
export async function run(rows:Row[], flag:boolean){
`
	row, other := []string{"Row.save"}, []string{"Other.save"}
	for _, tc := range []struct {
		name, use string
		want      []string
	}{
		{"cleanup", "(await load().finally(()=>new Other())).save()", row},
		{"unknown cleanup", "(await load().finally(missing)).save()", row},
		{"identity", "(await load().then(x=>x)).save()", row},
		{"mapper", "(await load().then(convert)).save()", other},
		{"async mapper", "(await load().then(async x=>new Other())).save()", other},
		{"composed", "(await Promise.resolve(load()).then(convert).finally(()=>0)).save()", other},
		{"array", "(await Promise.resolve(rows))[0].save()", row},
		{"plain", "(await Promise.resolve(new Row())).save()", row},
		{"unawaited", "load().then(convert).save()", nil},
		{"callback unresolved", "(await load().then(x=>missing(x))).save()", nil},
		{"rejection source", "(await load().then(x=>x,()=>new Other())).save()", nil},
		{"spread", "(await load().then(...handlers)).save()", nil},
		{"explicit", "(await load().then<Other>(convert)).save()", other},
		{"spread explicit", "(await load().then<Other>(...[convert] as const)).save()", other},
		{"explicit mismatch", "(await load().then<Other>(()=>1)).save()", nil},
		{"custom", "new Custom().finally().save()", other},
		{"thenable", "(await Promise.resolve(new Thenable())).save()", nil},
		{"shadowed", "const Promise={resolve:(row:Row)=>new Other()}; Promise.resolve(rows[0]).save()", other},
		{"tuple", "const [r]=await Promise.all([flag?load():Promise.resolve(undefined)]); if(r) r.save()", row},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.use+"\n}", tc.want) })
	}
}
