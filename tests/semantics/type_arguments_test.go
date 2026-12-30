package semantics_test

import (
	"slices"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=The same generic declaration serves distinct callers, including a callback
// whose contextual type depends on another argument at that very call.
// +link=component://docs/compiler/analysis.md#泛型实参推导
func TestTypeScriptInferredTypeArguments(t *testing.T) {
	const lib = `export interface Box<T> { current: T }
export function box<T>(value: T): Box<T> { return { current: value } }
export function unwrap<T>(value: Box<T>): T { return value.current }
export function identity<T>(value: T): T { return value }
export function visit<T>(items: readonly T[], fn: (value: T) => void): void {}
export function both<T>(one: T, two: T): T { return one }
export function lookup<A, B>(key: A, values: Promise<B[]>): Promise<B> { throw 0 }
export class Factory { make<T>(item: T): Box<T> { return box(item) } }
export type View<T> = Box<T>
export function viaAlias<T>(value: View<T>): T { return value.current }
export type Cycle = Box<Cycle>
export function recursive<T>(left: Cycle, right: T): T { return right }
export function fromBox<T>(box: Box<Box<T>>): T { return box.current.current }`
	const model = `export class A { save() {} }
export class B { save() {} }`
	const use = `import { A as Item, B } from "../model/items"
import { box, identity, visit, unwrap, both, lookup, Factory, Box, fromBox, viaAlias, recursive, Cycle } from "../lib/api"
class A { save() {} }
export async function run(
  a: Item, b: B, items: Item[], unknownValue: unknown, factory: Factory,
  pending: Promise<B[]>, nested: Box<Box<Item>>, cycle: Cycle
) {
  box(a).current.save()
  identity(b).save()
  visit(items, x => x.save())
  identity(new Item()).save()
  factory.make(b).current.save()
  unwrap(box(a)).save()
  both(a, a).save()
  both(a, b).save()
  both(a, unknownValue).save()
  both(a, ...items).save()
  identity<unknown>(a).save()
  identity(...items).save()
  const stored = box(b)
  stored.current.save()
  const result = await lookup(a, pending)
  result.save()
  fromBox(nested).save()
  identity(box(a)).current.save()
  viaAlias(box(b)).save()
  recursive(cycle, a).save()
  identity<Item>(b).save()
}`
	lines := strings.Split(use, "\n")
	const callback = "visit(items, x => x.save())"
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		docs := []cg.Document{
			{Path: "app/use.ts", Content: []byte(use)},
			{Path: "lib/api.ts", Content: []byte(lib)},
			{Path: "model/items.ts", Content: []byte(model)},
		}
		g, _, err := cg.Analyze(t.Context(), "type-arguments", docs, cg.Options{Level: level, Admission: cg.AnalysisAdmission()})
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]string{
			"box(a).current.save()":           "A.save",
			"identity(b).save()":              "B.save",
			callback:                          "A.save",
			"identity(new Item()).save()":     "A.save",
			"factory.make(b).current.save()":  "B.save",
			"unwrap(box(a)).save()":           "A.save",
			"both(a, a).save()":               "A.save",
			"stored.current.save()":           "B.save",
			"result.save()":                   "B.save",
			"fromBox(nested).save()":          "A.save",
			"identity(box(a)).current.save()": "A.save",
			"viaAlias(box(b)).save()":         "B.save",
			"recursive(cycle, a).save()":      "A.save",
			"identity<Item>(b).save()":        "A.save",
		}
		var proof string
		for _, rel := range g.Relations() {
			if rel.Kind != cg.Calls || rel.Location.Path != "app/use.ts" {
				continue
			}
			target, _ := g.Node(rel.Target)
			if target.Name != "save" {
				continue
			}
			expr := strings.TrimSpace(lines[rel.Location.Line-1])
			if target.Location.Path != "model/items.ts" || target.QualifiedName != want[expr] || rel.Confidence != cg.Constrained {
				t.Errorf("%s %s unexpected %s %s %s", level, expr, target.Location.Path, target.QualifiedName, rel.Confidence)
			}
			if expr == callback {
				proof = rel.ID
			}
			delete(want, expr)
		}
		if len(want) != 0 {
			t.Errorf("%s missing calls %v", level, want)
		}
		for _, label := range []string{"Document", "Directory"} {
			rows := query(t, g, "MATCH (:"+label+")-[d:depends_on]->(:"+label+") RETURN d", nil)
			found := 0
			for _, row := range rows {
				if slices.Contains(row["d"].(cg.Relation).SourceRelationIDs, proof) {
					found++
				}
			}
			if found != 1 {
				t.Errorf("%s lost %s callback evidence", level, label)
			}
		}
	}
}

// +case=Object properties supply independent evidence for callbacks and results across documents.
// +link=component://docs/compiler/analysis.md#泛型实参推导
func TestTypeScriptPropertyInference(t *testing.T) {
	const model = `export class Row { save() {} }
export class Other { save() {} }
export interface Source { choices: Row[] }`
	const api = `type Options<V> = { choices: readonly V[]; render?: (item: V) => void }
export function select<T>(options: { choices: readonly T[]; render?: (item: T) => void }): T { throw 0 }
export function aliased<T>(options: Options<T>): T { throw 0 }
export function nested<T>(options: { data: { rows: T[] } }): T { throw 0 }
export function pair<T>(options: { left: T; right: T }): T { throw 0 }
export function batch<T>(rows: {value:T}[]):T {throw 0}
export function wrap<T>(options: { value: T }): T { throw 0 }`
	const head = `import { Row, Other, Source } from "../model/items"
import { select, aliased, nested, pair, wrap, batch } from "../api/list"
export function check(choices:Row[], other:Other[], src:Source, unknownValue:unknown) {
`
	row, other := []string{"Row.save"}, []string{"Other.save"}
	for _, tc := range []struct {
		name, expr string
		want       []string
	}{
		{"callback", `select({ choices, render: item => item.save() })`, row},
		{"order", `select({ render: item => item.save(), choices: other })`, other},
		{"result", `select({ choices }).save()`, row},
		{"bound alias", `aliased({ choices, render: item => item.save() })`, row},
		{"declared source", `select(src).save()`, row},
		{"nested", `nested({data:{rows:choices}}).save()`, row},
		{"agree", `pair({left:new Row(),right:new Row()}).save()`, row},
		{"conflict", `pair({left:new Row(),right:new Other()}).save()`, nil},
		{"missing", `pair({left:new Row()}).save()`, nil},
		{"unknown", `pair({left:new Row(),right:unknownValue}).save()`, nil},
		{"spread", `select({...src}).save()`, row},
		{"overwritten", `select({choices,...unknownValue}).save()`, nil},
		// +case=An unknown spread invalidates the generic input (TS2698).
		// A valid spread preserves the final field's source.
		// +link=component://docs/compiler/analysis.md#泛型实参推导
		{"last write", `select({...unknownValue,choices}).save()`, nil},
		{"valid last write", `const initial={choices:other}; select({...initial,choices}).save()`, row},
		{"valid last spread", `const initial={choices:other}; select({...src,...initial}).save()`, other},
		{"index alone", `const map:Record<string, Row>=missing; wrap(map).save()`, nil},
		{"explicit", `select<Other>({choices}).save()`, other},
		{"explicit unknown", `select<Unknown>({choices}).save()`, nil},
		{"array of objects", `batch([{value:new Row()}]).save()`, row},
		{"shadowed member", `const x={value:new Row()}; x.value=unknownValue; wrap(x).save()`, nil},
		{"wrong layer", `select({choices:new Row()}).save()`, nil},
		{"local write", `const x={value:new Row()}; x.value=new Other(); wrap(x).save()`, other},
		{"distinct calls", `select({choices}).save(); select({choices:other}).save()`, []string{"Other.save", "Row.save"}},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.expr+"\n}", tc.want) })
	}
}

// +case=Infer the slot from data fields before typing the method or callback.
// +link=component://docs/compiler/analysis.md#泛型实参推导
func TestTypeScriptInterfaceInference(t *testing.T) {
	const model = `export class Row { save() {} }
export class Other { save() {} }
export interface Box<V> { item: V }
export interface Job<V> { item: V; run(): void }
export interface Menu<V> { choices: readonly V[]; render: (value: V) => void }
export interface Pair<V> { left: V; right: V }
export interface Container<V> { box: Box<V> }
export interface Source { item: Row }
export interface Phantom<V> { label: string }
export interface Recursive<V> { next: Recursive<V> }
export interface Duo<A,B> {first:A; second:B}
export interface Extended<V> extends Box<V> { item:V }
export interface Merged<V> { item:V }
export interface Merged<V> { other:V }`
	const api = `import type { Box, Job, Menu, Pair, Container, Phantom, Recursive, Duo, Extended, Merged } from "../model/items"
export function register<T>(seed: T, job: Job<T>) {}
export function open<T>(box: Box<T>): T { return box.item }
export function pick<T>(menu: Menu<T>): T { throw 0 }
export function join<T>(pair: Pair<T>): T { throw 0 }
export function nested<T>(x: Container<T>): T { throw 0 }
export function unpack<T>(x: Box<T[]>): T { throw 0 }
export function opaque<T>(x: Phantom<T>): T { throw 0 }
export function cycle<T>(x: Recursive<T>): T { throw 0 }
export function second<T,U>(x: Duo<U,T>): T { throw 0 }
export function merged<T>(x: Merged<T>):T {throw 0}
export function derived<T>(x: Extended<T>):T {throw 0}`
	const head = `import {Row, Other, Box, Source, Phantom} from "../model/items"
import {register, open, pick, join, nested, unpack, opaque, cycle, second, merged, derived} from "../api/list"
export function use(item:Row, choices:Row[], other:Other, src:Source, box:Box<Other>, tag:Phantom<Row>) {
`
	row, other := []string{"Row.save"}, []string{"Other.save"}
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"receiver", `register(item, {item, run(){this.item.save()}})`, row},
		{"literal", `open({item}).save()`, row},
		{"spread", `open({...src}).save()`, row},
		{"other declaration", `open(src).save()`, row},
		{"same declaration", `open(box).save()`, other},
		{"callback", `pick({render: x=>x.save(), choices})`, row},
		{"nested", `nested({box: {item}}).save()`, row},
		{"wrapper", `unpack({item: choices}).save()`, row},
		{"wrong wrapper", `unpack({item}).save()`, nil},
		{"agree", `join({left:item,right:item}).save()`, row},
		{"conflict", `join({left:item,right:other}).save()`, nil},
		{"missing", `join({left:item}).save()`, nil},
		{"unknown", `join({left:item,right:missing}).save()`, nil},
		{"conflicting seed", `register(other, {item, run(){this.item.save()}})`, nil},
		{"same phantom", `opaque(tag).save()`, row},
		{"unconstrained phantom", `opaque({label:"x"}).save()`, nil},
		{"cycle", `cycle({next:missing}).save()`, nil},
		{"slot order", `second({first:item,second:other}).save()`, other},
		{"local write", `const x={item}; x.item=other; open(x).save()`, other},
		{"spread overwrite", `open({item,...missing}).save()`, nil},
		{"explicit", `open<Other>({item}).save()`, other},
		{"merged", `merged({item,other}).save()`, nil},
		{"base", `derived({item}).save()`, row},
		{"base missing item", `derived({}).save()`, nil},
		{"base unresolved item", `derived({item:missing}).save()`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.body+"\n}", tc.want) })
	}
}

// +case=Constructors share class slots across their parameters and members,
// with a separate substitution for every new expression.
// +link=component://docs/compiler/analysis.md#泛型实参推导
func TestTypeScriptConstructorArguments(t *testing.T) {
	const model = `export class Row { save() {} }
export class Other { save() {} }`
	const api = `import { Row } from "../model/items"
export class Box<T, U=T> {
  constructor(public item: T, onItem?: (x:T)=>void) {}
  extra!: U
}
export class Pair<T=Row> { constructor(public item:T, second:T) {} }
export class Wrapped<T=Row> { item!:T; constructor(seed:T | string) {} }
export class Overloaded<T> { item!:T; constructor(seed:T); constructor(seed:T) {} }`
	const head = `import { Row, Other } from "../model/items"
import { Box as Holder, Pair, Wrapped, Overloaded } from "../api/list"
export function run(row:Row, other:Other, rows:Row[], pairs:readonly (readonly [Other,Row])[],
  input:Iterable<[Other,Row]>, source:Map<Other,Row>, unknownValue:unknown) {
`
	row, other := []string{"Row.save"}, []string{"Other.save"}
	for _, tc := range []struct {
		name, expr string
		want       []string
	}{
		{"instances", `new Holder(row).item.save(); new Holder(other).item.save()`, []string{"Other.save", "Row.save"}},
		{"default uses inferred slot", `new Holder(row).extra.save()`, row},
		{"callback", `new Holder(other, x => x.save())`, other},
		{"explicit callback", `new Holder<Row>(row, x => x.save())`, row},
		{"conflicting", `new Pair(row, other).item.save()`, nil},
		{"unresolved", `new Pair(row, unknownValue).item.save()`, nil},
		{"spread", `new Pair(row, ...rows).item.save()`, nil},
		{"unsupported input", `new Wrapped(unknownValue).item.save()`, nil},
		{"overload", `new Overloaded(row).item.save()`, nil},
		{"typed entries", `new Map(pairs).get(other)?.save()`, row},
		{"iterable", `for(const key of new Map(input).keys()) key.save()`, other},
		{"copy", `new Map(source).get(other)?.save()`, row},
		{"literal", `new Map([[other,row]]).get(other)?.save()`, row},
		{"const literal", `new Map([[other,row]] as const).get(other)?.save()`, row},
		{"independent slot", `new Map([[unknownValue,row]]).get(0)?.save()`, row},
		{"multiple pairs", `new Map([[other,row],[other,new Row()]]).get(other)?.save()`, row},
		{"map callback", `new Map(rows.map(x => [other,x])).get(other)?.save()`, row},
		{"map const callback", `new Map(rows.map(x => [other,x] as const)).get(other)?.save()`, row},
		{"fallback", `new Map(rows?.map(x => [other,x]) ?? []).get(other)?.save()`, row},
		{"ordinary arrays", `const items=[[other,row]]; new Map(items).get(other)?.save()`, nil},
		{"not entries", `new Map(rows).get(other)?.save()`, nil},
		{"mixed widths", `new Map([[other,row],[other,row,row]]).get(other)?.save()`, nil},
		{"unknown value", `new Map([[other,row],[other,unknownValue]]).get(other)?.save()`, nil},
		{"async only", `const items: AsyncIterable<[Other, Row]> = missing; new Map(items).get(other)?.save()`, nil},
		{"wrong width", `new Map([[other,row,row]]).get(other)?.save()`, nil},
		{"explicit unknown", `new Map<Other, unknown>(pairs).get(other)?.save()`, nil},
		{"shadowed", `class Map { constructor(values:unknown){} }; new Map(pairs).get(other)?.save()`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.expr+"\n}", tc.want) })
	}
}

// +case=A callback result can occur after several property and array
// projections. Only the caller owns the solution to each type parameter.
// +link=component://docs/compiler/analysis.md#泛型实参推导
func TestTypeScriptNestedCallbackResults(t *testing.T) {
	const model = `export class Row { save() {} onlyA() {} }
export class Other { save() {} }
export interface Source<V> { load: () => Promise<V[]> }
export interface Reader<V> { load(): Promise<V[]> }
export function load(): Promise<Row[]> { throw 0 }`
	const api = `import type { Source, Reader } from "../model/items"
export function one<T>(s: Source<T>): Promise<T[]> { throw 0 }
export function many<T>(xs: readonly Source<T>[]): Promise<T[]> { throw 0 }
export function method<T>(x: Reader<T>): Promise<T[]> { throw 0 }
export function nested<T>(x: {source:{load:()=>{items:T[]}}}): T { throw 0 }
export function batch<T>(loads: (()=>T)[]): T { throw 0 }
export function chain<T>(handlers: {load:()=>T, show:(x:T)=>void}): T { throw 0 }
export function agree<T>(handlers: {left:()=>T, right:()=>T}): T { throw 0 }
export function ordered<T>(handlers: {load:()=>T, initial:T}): T { throw 0 }
export function output<T>(x: {load:()=>T}): T { throw 0 }
export interface Options<T> {
  build:(value:Readonly<T>)=>{value:T}[]
  seed:T
  show:(value:T)=>void
}
export function configure<T>(o:Options<T>) {}
export function feedback<T>(o: {step:(input:T)=>T}):T {throw 0}`
	const head = `import {Row,Other,load} from "../model/items"
import {one,many,method,nested,batch,chain,agree,ordered,output,configure,feedback} from "../api/list"
export async function use(unknownValue:unknown, row:Row, other:Other) {
`
	row, other := []string{"Row.save"}, []string{"Other.save"}
	for _, tc := range []struct {
		name, expr string
		want       []string
	}{
		{"property", `(await one({load:async ():Promise<Row[]>=>[]}))[0].save()`, row},
		{"array", `(await many([{load:async ():Promise<Row[]>=>[]}]))[0].save()`, row},
		{"inferred", `(await many([{load:async ()=>[other]}]))[0].save()`, other},
		{"function expression", `(await one({load:async function(){return [row]}}))[0].save()`, row},
		{"method value", `(await one({async load(){return [row]}}))[0].save()`, row},
		{"method signature", `(await method({async load(){return [row]}}))[0].save()`, row},
		{"shorthand", `(await one({load}))[0].save()`, row},
		{"named", `(await one({load:load}))[0].save()`, row},
		{"spread", `const src={load}; (await one({...src}))[0].save()`, row},
		{"nested", `nested({source:{load:()=>({items:[row]})}}).save()`, row},
		{"array of functions", `batch([()=>row]).save()`, row},
		{"typed array", `batch([():Row=>row]).save()`, row},
		{"two functions", `batch([()=>row,()=>new Row()]).save()`, row},
		{"two objects", `(await many([{load:async()=>[row]},{load:async()=>[new Row()]}]))[0].save()`, row},
		{"context", `chain({show:x=>x.save(),load:()=>row})`, row},
		{"independent seed", `configure({build:x=>missing(x), seed:row, show:x=>x.save()})`, row},
		{"reordered", `configure({show:x=>x.save(),seed:other,build:()=>missing()})`, other},
		{"context only", `feedback({step:()=>row}).save()`, row},
		{"unresolved seed", `configure({seed:missing,build:()=>[{value:row}],show:x=>x.save()})`, nil},
		{"shared member", `batch([()=>row,()=>other]).save()`, []string{"Other.save", "Row.save"}},
		{"one-sided member", `batch([()=>row,()=>other]).onlyA()`, nil},
		{"separate applications", `output({load:()=>row}).save();output({load:()=>other}).save()`, []string{"Other.save", "Row.save"}},
		{"consistent", `agree({left:()=>row,right:()=>row}).save()`, row},
		{"conflict", `agree({left:()=>row,right:()=>other}).save()`, nil},
		{"data conflict", `ordered({initial:row,load:()=>other}).save()`, nil},
		{"unknown", `agree({left:()=>row,right:()=>unknownValue}).save()`, nil},
		{"missing branch", `batch([()=>row,()=>missing]).save()`, nil},
		{"unknown branch", `(await many([{load:async()=>[row]},{load:missing}]))[0].save()`, nil},
		{"wrong layer", `(await one({load:()=>[row]}))[0].save()`, nil},
		{"explicit", `(await many<Other>([{load:async ()=>[row]}]))[0].save()`, other},
		{"explicit unknown", `(await many<unknown>([{load:async ()=>[row]}]))[0].save()`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.expr+"\n}", tc.want) })
	}
}

// +case=Rebuild the same TSX use without its peer, with the peer, and
// after import resolution explicitly revokes access to that peer.
// +link=component://docs/frontend/typescript.md#编译器提供的接收者类型
func TestSourceMemberPartialCompilation(t *testing.T) {
	const use = `import {identity, Box, Item} from "../lib/model"
class Base {save(){}}
export function run(box: Box<Item>){ /* 调用 */ identity(box.current).save() }`
	const model = `// 类型
export interface Box<T> { current: T }
export function identity<T>(v:T):T{return v}
export class Base {save(){}}
export class Item extends Base {}`
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		b, err := cg.NewBatch("members", cg.Options{Level: level, Admission: cg.AnalysisAdmission()})
		if err != nil {
			t.Fatal(err)
		}
		add := func(path, text string) cg.FactImport {
			t.Helper()
			f, err := b.Extract(t.Context(), cg.Document{Path: path, Content: []byte(text)})
			if err != nil {
				t.Fatal(err)
			}
			if err = b.Add(f); err != nil {
				t.Fatal(err)
			}
			if len(f.Imports) > 0 {
				return f.Imports[0]
			}
			return cg.FactImport{}
		}
		check := func(want int) {
			t.Helper()
			g, _, err := b.Analyze(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			var calls, reads int
			for _, r := range g.Relations() {
				if r.Location.Path != "app/use.tsx" {
					continue
				}
				n, _ := g.Node(r.Target)
				switch {
				case r.Kind == cg.Calls && n.Name == "save":
					if n.QualifiedName != "Base.save" || r.Evidence[0].Basis != "inherited_method" {
						t.Fatalf("%s: %+v -> %s", level, r, n.QualifiedName)
					}
					calls++
				case r.Kind == cg.Reads && n.Name == "current":
					if n.QualifiedName != "Box.current" {
						t.Fatal(n)
					}
					reads++
				default:
					continue
				}
				if n.Location.Path != "lib/model.ts" || r.Confidence != cg.Constrained {
					t.Fatalf("%s: %+v -> %+v", level, r, n)
				}
				checkDependencyEvidence(t, g, r.ID)
			}
			if calls != want || reads != want {
				t.Fatalf("%s: calls %d reads %d, want %d each", level, calls, reads, want)
			}
		}
		imp := add("app/use.tsx", use)
		check(0)
		add("lib/model.ts", model)
		check(1)
		if err = b.SetInputs(nil, []cg.ImportResolution{{Document: "app/use.tsx", Import: imp, Confidence: cg.Exact, Basis: "fixture"}}); err != nil {
			t.Fatal(err)
		}
		check(0)
	}
}
