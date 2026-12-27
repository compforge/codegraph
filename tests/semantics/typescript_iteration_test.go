package semantics_test

import "testing"

// +case=Across a module boundary, the chosen slot alone determines the
// method target, even if the key and the value share the same method name.
// +link=component://docs/compiler/analysis.md#迭代与位置投影
func TestTypeScriptIteration(t *testing.T) {
	const model = `export class Key { save() {} }
export class Item { save() {} }`
	const api = `import { Key, Item } from "../model/items"
export type { Key, Item }
export type Pair<T> = readonly [Key, T]
export function rows(): readonly Item[] { throw 0 }
export function pairs(): Iterable<Pair<Item>> { throw 0 }
export function table(): ReadonlyMap<Key, Item> { throw 0 }
export function make() { return new Map<string, Item>() }
export function second<T>(pair: readonly [Key, T]): T { throw 0 }
export function entry<T>(p: [number, T]): T { return p[1] }
export function lookup<T>(items: ReadonlyMap<Key, T>): T { throw 0 }
export class Store { get(key: Key): Key { throw 0 } values(): Iterable<Key> { throw 0 } }`
	const head = `import { rows, pairs, table, make, second, entry, lookup, Store } from "../api/list"
import type { Key, Item, Pair } from "../api/list"
export function run(key: Key, i: number, pair: Pair<Item>, store: Store) {
  const xs = rows()
  const dict = table();
`
	item, key := []string{"Item.save"}, []string{"Key.save"}
	for _, tc := range []struct {
		name, use string
		want      []string
	}{
		{"tuple index", "pair[1].save()", item},
		{"tuple binding", "const [k] = pair; k.save()", key},
		{"skip slot", "const [/* key */, x] = pair; x.save()", item},
		{"nested", "const p: [Key, [Item, Key]] = missing; const [, [x]] = p; x.save()", item},
		{"labels", "const p: [key: Key, value: Item] = missing; p[1].save()", item},
		{"unknown sibling", "const p: [unknown, Item] = missing; p[1].save()", item},
		{"iteration of tuple", "for (const x of pair) x.save()", []string{"Item.save", "Key.save"}},
		{"iteration of iterable", "for (const [,x] of pairs()) x.save()", item},
		{"iterator spread", "[...pairs()].map(([,x]) => x.save())", item},
		{"generic tuple", "second(pair).save()", item},
		{"generic synthesized tuple", "for (const p of xs.entries()) entry(p).save()", item},
		{"bound iterable", "function each<T extends Iterable<Item>>(ys: T) {for(const x of ys) x.save()}", item},
		{"bound map", "function get<T extends Map<Key, Item>>(m: T) {m.get(key)?.save()}", item},
		{"array entries", "for (const [,x] of xs.entries()) x.save()", item},
		{"array keys", "for (const k of xs.keys()) xs[k].save()", item},
		{"filtered elements", "const ys: Pick<Item, 'save'>[] = missing; for(const y of ys.values()) y.save()", item},
		{"filtered method", "const m: Omit<Map<Key, Item>, 'get'> = missing; m.get(key).save()", nil},
		{"array values", "for (const x of xs.values()) x.save()", item},
		{"array index", "for (const [k,x] of xs.entries()) xs[k].save()", item},
		{"array spread", "[...xs.entries()].map(([,x]) => x.save())", item},
		{"map key", "for (const [k] of dict) k.save()", key},
		{"map value", "for (const [,x] of dict.entries()) x.save()", item},
		{"map spread", "[...dict][0][1].save()", item},
		{"map keys", "for (const k of dict.keys()) k.save()", key},
		{"map values", "[...dict.values()].map(x => x.save())", item},
		{"map lookup", "dict.get(key)?.save()", item},
		{"map constructor", "make().get('a')?.save()", item},
		{"generic map", "lookup(dict).save()", item},
		{"declared method", "store.get(key).save()", key},
		{"declared iterable", "for (const x of store.values()) x.save()", key},
		{"shadowed type", "interface Map<K,V> {get(k: K): Key}; const m: Map<Key,Item> = missing; m.get(key).save()", key},
		{"shadowed value", "class Map<K,V> {get(k: K): Key {throw 0}}; new Map<Key,Item>().get(key).save()", key},
		{"untyped map", "new Map().get(key).save()", nil},
		{"unknown slot", "const p: [Item, unknown] = missing; p[1].save()", nil},
		{"rest tuple", "const p: [...Key[], Item] = missing; p[0].save()", nil},
		{"out of range", "pair[2].save()", nil},
		{"dynamic index", "pair[i].save()", nil},
		{"iterator index", "xs.values()[0].save()", nil},
		{"iterator callback", "dict.values().map(x => x.save())", nil},
		{"map index", "dict[0].save()", nil},
		{"map is not tuple", "second(dict).save()", nil},
		{"tuple is not map", "lookup(pair).save()", nil},
		{"index is not item", "for (const [k] of xs.entries()) k.save()", nil},
		{"unknown iteration", "for (const x of missing.values()) x.save()", nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.use+"\n}", tc.want) })
	}
}

// +case=Rest bindings keep declaration evidence for copied keys and rebase remaining tuple positions.
// +link=component://docs/compiler/analysis.md#解构与剩余绑定
func TestTypeScriptRestBinding(t *testing.T) {
	const model = `export class Item { save() {} }
export class Key { save() {} }
export interface Row<T> { key: Key; item: T; note?: T }
export interface Sub extends Row<Item> { tag: string }`
	const api = `import { Item, Key, Row } from "../model/items"
export function rows(): readonly Row<Item>[] { throw 0 }
export type Pair<T> = readonly [Key, T]`
	const head = `import { rows, Pair } from "../api/list"
import { Item, Key, Row, Sub } from "../model/items"
export function use(row:Row<Item>, pair:Pair<Item>, items:Item[], records:Iterable<Item>, name:string, sub:Sub) {
`
	item, key := []string{"Item.save"}, []string{"Key.save"}
	for _, tc := range []struct {
		name, use string
		want      []string
	}{
		{"object", `const {key, ...rest}=row; rest.item.save()`, item},
		{"excluded", `const {key, ...rest}=row; rest.key.save()`, nil},
		{"rename", `const {key:item, ...rest}=row; rest.item.save()`, item},
		{"renamed excluded", `const {key:other, ...rest}=row; rest.key.save()`, nil},
		{"quoted", `const {"key":k, ...rest}=row; rest.item.save()`, item},
		{"default", `const {key=new Key(), ...rest}=row; rest.item.save()`, item},
		{"default excluded", `const {key=new Key(), ...rest}=row; rest.key.save()`, nil},
		{"unknown key", `const {[name]:v, ...rest}=row; rest.item.save()`, nil},
		{"nested", `const {row:{key, ...rest}}={row}; rest.item.save()`, item},
		{"rest twice", `const {key,...first}=row; const {note,...rest}=first; rest.key.save(); rest.item.save()`, item},
		{"filtered source", `const src:Omit<Row<Item>,"key">=row; const {...rest}=src; rest.key.save(); rest.item.save()`, item},
		{"iteration", `for (const {key,...rest} of rows()) rest.note?.save()`, item},
		{"callback", `rows().map(({key,...rest})=>rest.item.save())`, item},
		{"parameter", `function f({key,...rest}:Row<Item>) {rest.item.save()}`, item},
		{"generic", `function f<T extends Row<Item>>(x:T){const {key,...rest}=x;rest.item.save()}`, item},
		{"inherited", `const {tag,...rest}=sub; rest.item.save()`, item},
		{"prototype", `const {...rest}=new Item(); rest.save()`, nil},
		{"prior write", `const x={v:new Key()}; x.v=new Item(); const {...rest}=x; rest.v.save()`, item},
		{"snapshot", `const x={v:new Key()}; const {...rest}=x; x.v=new Item(); rest.v.save()`, key},
		{"copy write", `const x={v:new Key()}; const {...rest}=x; rest.v=new Item(); rest.v.save();x.v.save()`, []string{"Item.save", "Key.save"}},
		{"spread after exclusion", `const {key,...rest}=row; const x={key:new Item(),...rest}; x.key.save()`, item},
		{"tuple", `const [first,...rest]=pair; rest[0].save()`, item},
		{"tuple hole", `const [, ...rest]=pair; rest[0].save()`, item},
		{"tuple exhausted", `const [a,b,...rest]=pair; rest[0].save()`, nil},
		{"index after split", `const x:[Key,Item]|[string,Item]=missing; const [,...rest]=x; rest[0].save()`, item},
		{"nested binding after split", `const x:[Key,Item]|[string,Item]=missing; const [,...rest]=x; const [v]=rest; v.save()`, item},
		{"tuple alternatives", `const x:[Key,Item]|[string,Item]=missing; const [,...rest]=x; for(const v of rest) v.save()`, item},
		{"array tail", `const f:(x:Key, ...xs:Item[])=>void = (...args) => { const [x,...rest]=args; rest[3].save() }`, item},
		{"tuple callback", `const ps:Pair<Item>[]=missing; ps.map(([, ...rest])=>rest[0].save())`, item},
		{"array", `const [a,...rest]=items; rest.map(x=>x.save())`, item},
		{"iterable", `const [, ...rest]=records; rest[1].save()`, item},
		{"nested array", `const {pair:[k,...rest]}={pair}; rest[0].save()`, item},
		{"unknown", `const [...rest]=missing; rest[0].save()`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.use+"\n}", tc.want) })
	}
}

// +case=Collecting asynchronous results preserves positions. Flattening
// removes array nesting without awaiting the elements.
// +link=component://docs/compiler/analysis.md#迭代与位置投影
func TestTypeScriptCollectionTransforms(t *testing.T) {
	const model = `export class Item {save(){}}
export class Other {save(){}}`
	const api = `import {Item, Other} from "../model/items"
export function load():Promise<Item> {throw 0}
export function pair<T>(t:T):readonly [Promise<Other>,Promise<T>] {throw 0}
export class Custom { flat():Other[] {throw 0} all(x:unknown):Promise<Other[]> {throw 0} }`
	const head = `import { Item,Other } from "../model/items"
import {load,pair,Custom} from "../api/list"
export async function run(item:Item, other:Other, pending:Promise<Item>[], stream:Iterable<Promise<Item>>, matrix:Item[][], cube:Item[][][], custom:Custom) {
`
	item, other := []string{"Item.save"}, []string{"Other.save"}
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"settled annotation", `const x: PromiseSettledResult<Item> = missing; if(x.status==="fulfilled") x.value.save()`, item},
		{"settled nested", `let xs: PromiseSettledResult<{rows:Item[]}>[]; const x=xs[0]!; const ys=x.status==="fulfilled"?x.value.rows:[item]; ys.some(y=>y.save())`, item},
		{"settled negative", `const x: PromiseSettledResult<Item> = missing; if(x.status==="rejected") return; x.value.save()`, item},
		{"settled presence", `const x: PromiseSettledResult<Item> = missing; if("value" in x) x.value.save()`, item},
		{"settled aliases", `type Outcome<T> = PromiseFulfilledResult<T> | PromiseRejectedResult; const x:Outcome<Item>=missing; if(x.status==="fulfilled") x.value.save()`, item},
		{"settled union payload", `const xs=await Promise.allSettled([item,other]); for(const x of xs) if(x.status==="fulfilled") x.value.save()`, []string{"Item.save", "Other.save"}},
		{"settled unguarded", `const x: PromiseSettledResult<Item> = missing; x.value.save()`, nil},
		{"settled rejected", `const x: PromiseSettledResult<Item> = missing; if(x.status==="rejected") x.value.save()`, nil},
		{"settled shadowed type", `type PromiseSettledResult<T>={value:Other}; const x:PromiseSettledResult<Item>=missing; x.value.save()`, other},
		{"settled tuple", `const [,x]=await Promise.allSettled([other,load()]); if(x.status==="fulfilled") x.value.save()`, item},
		{"settled unknown sibling", `const [,x]=await Promise.allSettled([missing,other]); if(x.status==="fulfilled") x.value.save()`, other},
		{"settled iterable", `const xs=await Promise.allSettled(stream); xs.flatMap(x=>x.status==="fulfilled"?[x.value]:[]).map(y=>y.save())`, item},
		{"settled field", `class Queue {
			private readonly tasks = new Map<string, Promise<{row:Item}>>()
			async flush(){
				const tasks=await Promise.allSettled(this.tasks.values())
				const rows=tasks.flatMap(t=>(t.status==="fulfilled"?[t.value.row]:[]))
				await Promise.allSettled(rows.map(row=>row.save()))
			}
		}`, item},
		{"private write preserves readonly neighbor", `class Queue {
			#limit: number
			readonly tasks=new Set<Item>()
			constructor(){this.#limit=1}
			flush(){this.tasks.forEach(x=>x.save())}
		}`, item},
		{"computed write invalidates readonly field", `class Queue {
			readonly tasks=new Set<Item>()
			constructor(key:string,next:Set<Item>){this[key]=next}
			flush(){this.tasks.forEach(x=>x.save())}
		}`, nil},
		{"readonly initializer reassigned", `class Queue {
			readonly tasks=new Set<Item>()
			constructor(next:Set<Item>){this.tasks=next}
			flush(){this.tasks.forEach(x=>x.save())}
		}`, nil},
		{"settled array", `const xs=await Promise.allSettled(pending); for(const x of xs) if(x.status!=="rejected") x.value.save()`, item},
		{"settled before await", `const xs=Promise.allSettled(pending); const x=xs[0]; if(x.status==="fulfilled") x.value.save()`, nil},
		{"settled shadowed value", `const Promise=custom; const [x]=await Promise.allSettled([item]); if(x.status==="fulfilled") x.value.save()`, nil},
		{"position", `const [x]=await Promise.all([load(),other]); x.save()`, item},
		{"unknown sibling", `const [,x]=await Promise.all([missing,load()]); x.save()`, item},
		{"plain value", `const xs=await Promise.all([load(),other]); xs[1].save()`, other},
		{"typed tuple", `const [a,b]=await Promise.all(pair(item)); a.save(); b.save()`, []string{"Item.save", "Other.save"}},
		{"rest", `const [, ...xs]=await Promise.all([missing,load()]); xs[0].save()`, item},
		{"array", `const xs=await Promise.all(pending); xs.map(x=>x.save())`, item},
		{"iterable", `const xs=await Promise.all(stream); xs[0].save()`, item},
		{"mapped input", `const xs=await Promise.all(matrix.map(()=>load())); xs[0].save()`, item},
		{"tuple iteration", `const xs=await Promise.all([load(),other]); for(const x of xs)x.save()`, []string{"Item.save", "Other.save"}},
		{"tuple alias", `const a=[load(),other] as const; const xs=await Promise.all(a); xs[1].save()`, other},
		{"tuple parenthesis", `const [x]=await Promise.all(([load(),other])); x.save()`, item},
		{"array inside tuple", `const [xs]=await Promise.all([pending]); xs[0].save()`, nil},
		{"await inside array", `const [xs]=await Promise.all([pending]); (await xs[0]).save()`, item},
		{"flat map tuple", `matrix.flatMap(x=>[item,other] as const).map(x=>x.save())`, []string{"Item.save", "Other.save"}},
		{"tuple callback", `const xs=await Promise.all([load(),load()]); xs.map(x=>x.save())`, item},
		{"before await", `const xs=Promise.all(pending); xs[0].save()`, nil},
		{"shadow", `const Promise=custom; const xs=await Promise.all([item]); xs[0].save()`, other},
		{"unknown", `const xs=await Promise.all(missing); xs[0].save()`, nil},
		{"async only", `const ys:AsyncIterable<Item>=missing; const xs=await Promise.all(ys); xs[0].save()`, nil},
		{"generic bound", `async function f<T extends Iterable<Promise<Item>>>(s:T){ const xs=await Promise.all(s); xs[0].save() }`, item},
		{"explicit type", `const xs=await Promise.all<Other>(pending); xs[0].save()`, other},
		{"explicit type mismatch", `const xs=await Promise.all<Other>([1]); xs[0].save()`, nil},
		{"unknown spread", `const xs=await Promise.all([item,...missing]); xs[0].save()`, nil},
		{"flat callback", `matrix.flat().map(x=>x.save())`, item},
		{"flat scalar", `matrix[0].flat()[0].save()`, item},
		{"flat once", `cube.flat()[0].save()`, nil},
		{"flat zero", `matrix.flat(0)[0][0].save()`, item},
		{"flat one", `matrix.flat(1)[0].save()`, item},
		{"flat depth", `cube.flat(2)[0].save()`, item},
		{"flat excess depth", `cube.flat(9999999)[0].save()`, item},
		{"flat dynamic", `matrix.flat(missing)[0].save()`, nil},
		{"flat spread", `matrix.flat(...missing)[0].save()`, nil},
		{"flat twice", `cube.flat().flat()[0].save()`, item},
		{"flat promise", `pending.flat()[0].save()`, nil},
		// +case=Flattened array access has no particular tuple slot.
		// +link=component://docs/compiler/analysis.md#迭代与位置投影
		{"flat tuple", `const x: [Item,Other][] = missing; x.flat()[0].save()`, nil},
		{"flat tuple common member", `const x: [Item,Item][] = [[item,item]]; x.flat()[0].save()`, item},
		{"consume tuple", `for(const x of [item,other] as const) x.save()`, []string{"Item.save", "Other.save"}},
		{"flat shadow", `custom.flat()[0].save()`, other},
		{"compose", `const xs=await Promise.all(matrix.map(async row=>row)); xs.flat().map(x=>x.save())`, item},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.body+"\n}", tc.want) })
	}
}

// +case=The cache expression can return an existing promise or the value
// just assigned. Await each alternative at its own tuple position.
// +link=component://docs/frontend/typescript.md#联合类型的条件收窄
func TestTypeScriptPromiseCached(t *testing.T) {
	const model = `export class A { save() {} }
export class B { save() {} }`
	const api = `import { A, B } from "../model/items"
export interface State { row?: A }
export function load(): Promise<A> { throw 0 }
export function other(): Promise<B> { throw 0 }`
	const head = `import { State, load, other } from "../api/list"
import { A, B } from "../model/items"
class Client {
  #pending?: Promise<A>
  constructor(readonly state: State) {}
  async run(flag: boolean) {
    const [, row] = await Promise.all([other(), `
	for _, tc := range []struct {
		name, expr string
		want       []string
	}{
		{"plain", "flag ? this.state.row ?? load() : undefined", []string{"A.save"}},
		{"cache", "flag ? this.state.row ?? (this.#pending ??= load()) : undefined", []string{"A.save"}},
		{"both", "this.#pending ??= other()", []string{"A.save", "B.save"}},
		{"unknown", "this.#pending ??= missing()", nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.expr+`]); row?.save() } }`, tc.want) })
	}
}
