package semantics_test

import "testing"

// +case=Call targets follow composed type expressions across modules.
// The caller sees only the API and has no import of either concrete class.
// +link=component://docs/compiler/analysis.md#类型求值
func TestTypeScriptTypeEvaluation(t *testing.T) {
	const model = `export class Row { save() {} }
export class Key { save() {} }`
	const api = `import { Row, Key } from "../model/items"
export type { Row, Key }
export interface Batch { items: readonly Row[]; pair: [Key, Row]; next: Batch }
export interface Box<T> { item: T; callback: (x:T) => T; read(x:T): Promise<T> }
export let changing: Box<Row> = missing
export const api: { client: Box<Row> } = missing
export type Value<T> = T["item"]
export type Items<T> = T["items"][number]
export type Unwrap<T> = Awaited<ReturnType<T>>
export function load(key:Key, unused:unknown, row:Row): Promise<Row[]> { throw 0 }
export function inferred() { return new Row() }
export function first<T>(box:Box<T>): Box<T>["item"] { return box.item }
export function batch(): Items<Batch> { throw 0 }
export function visit(fn:(row:Parameters<typeof load>[2])=>void) {}
export function later(): ReturnType<typeof inferred> { throw 0 }
export type Callback<T> = (x:Key,y:T) => Promise<T>
export type Cycle = Cycle["item"]
export type Loop<T> = Loop<T>["item"]
export type Wrapped = NonNullable<Row | null | undefined>
export function overload(x: Key): Key
export function overload(x: Row): Row
export function overload(x: Key | Row): Key | Row {return x}
`
	const head = `import type * as ns from "../api/list"
import { api, changing, load, inferred, first, batch, visit, later, overload } from "../api/list"
import type { Batch, Box, Value, Items, Unwrap, Row, Key, Callback, Cycle, Loop, Wrapped } from "../api/list"
export function run(rows:Box<Row>, keys:Box<Key>) {
`
	row, key := []string{"Row.save"}, []string{"Key.save"}
	both := []string{"Key.save", "Row.save"}
	for _, tc := range []struct {
		name, use string
		want      []string
	}{
		// +case=Resolve a qualified type query from its lexical root, preserving
		// receiver substitutions across imports and ignoring same-named siblings.
		{"local method", `const x:Awaited<ReturnType<typeof rows.read>>=missing; x.save()`, row},
		{"nested method", `const x:Awaited<ReturnType<typeof api.client.read>>=missing; x.save()`, row},
		{"namespace method", `const x:Parameters<typeof ns.api.client.read>[0]=missing; x.save()`, row},
		{"query shadow", `const api: {client:Box<Key>}=missing;const x: typeof api.client.item=missing; x.save()`, key},
		{"mutable export", `const x:typeof changing.item=missing; x.save()`, nil},
		{"unknown member", `const x:typeof api.noSuch.client.item=missing; x.save()`, nil},
		{"unknown numeric", `const x: (Row[]|unknown)[number]=missing; x.save()`, nil},
		{"bounded number", `function read<T extends Row[]>(x:T[number]) {x.save()}`, row},
		{"bounded tuple", `function read<T extends [Key,Row]>(x:T[0]) {x.save()}`, key},
		{"bounded key", `function read<T extends Box<Row>>(x:T["item"]) {x.save()}`, row},
		{"overload", `const x: ReturnType<typeof overload> = missing; x.save()`, nil},
		{"filter after projection", `const x: Omit<Value<Box<Row>>, "save">=missing; x.save()`, nil},
		{"parameter guard", `const x: Parameters<typeof first>[0] = missing; x.item.save()`, nil},
		{"function property result", `const x: ReturnType<Box<Row>["callback"]> = missing; x.save()`, row},
		{"function query alias", `type Fn=typeof load;type First<F>=Parameters<F>[0];const x:First<Fn>=missing;x.save()`, key},
		// +case=Static alternatives must agree on the declaration of save.
		{"nonnullable union", `const x: NonNullable<Row | Key | null> = missing; x.save()`, nil},
		{"shared declaration", `const x: NonNullable<(Row & {kind:"a"}) | (Row & {kind:"b"}) | null> = missing; x.save()`, row},
		{"indexed union", `const x: (Box<Row> | Box<Key>)["item"] = missing; x.save()`, nil},
		{"indexed shared declaration", `const x: (Box<Key & {a:1}> | Box<Key & {b:2}>)["item"] = missing; x.save()`, key},
		{"indexed intersection", `const x: (Box<Row> & { name:Key })["item"] = missing; x.save()`, row},
		{"value shadow", `const load=0; const x: Parameters<typeof load>[0] = missing; x.save()`, nil},
		{"parameter utility shadow", `type Parameters<T> = [Row]; const x: Parameters<typeof load>[0] = missing; x.save()`, row},
		{"nested", `const x: Batch["next"]["items"][number] = missing; x.save()`, row},
		{"tuple", `const x: Batch['pair'][0] = missing; x.save()`, key},
		{"tuple number", `const x: Batch["pair"][number] = missing; x.save()`, nil},
		{"tuple second", `const x: Batch["pair"][1] = missing; x.save()`, row},
		{"property", `const x: Box<Row>["item"] = missing; x.save()`, row},
		{"generic alias", `const x: Value<Box<Row>> = missing; const y: Value<Box<Key>> = missing; x.save(); y.save()`, both},
		{"repeated alias", `const x: Value<Value<Box<Box<Row>>>> = missing; x.save()`, row},
		{"applied result", `first(rows).save(); first(keys).save()`, both},
		{"returned alias", `batch().save()`, row},
		{"numeric", `const x: Items<Batch> = missing; x.save()`, row},
		{"callback context", `visit(x=>x.save())`, row},
		{"parameters", `const x: Parameters<typeof load>[2] = missing; x.save()`, row},
		{"tuple binding", `const [k,,x]: Parameters<typeof load> = missing; k.save(); x.save()`, both},
		{"inferred result", `const x: ReturnType<typeof inferred> = missing; x.save()`, row},
		{"signature order", `later().save()`, row},
		{"result", `const x: Awaited<ReturnType<typeof load>>[number] = missing; x.save()`, row},
		{"generic signature", `const x: Unwrap<typeof load>[number] = missing; x.save()`, row},
		{"function alias", `const x: Parameters<Callback<Row>>[1] = missing; x.save()`, row},
		{"function result", `const x: Awaited<ReturnType<Callback<Row>>> = missing; x.save()`, row},
		{"function property", `const x: Parameters<Box<Row>["callback"]>[0] = missing; x.save()`, row},
		{"method signature", `const x: Parameters<Box<Key>["read"]>[0] = missing; x.save()`, key},
		{"method result", `const x: Awaited<ReturnType<Box<Row>["read"]>> = missing; x.save()`, row},
		{"nullable", `const x: Wrapped = missing; x.save()`, row},
		{"promise layers", `const x: Awaited<Promise<PromiseLike<Row>>> = missing; x.save()`, row},
		{"await union", `const x: Awaited<Promise<Row> | Key> = missing; x.save()`, nil},
		{"await shared declaration", `const x: Awaited<Promise<Key> | Key> = missing; x.save()`, key},
		{"outer array", `const xs: Value<Box<Row>>[] = missing; xs[0].save()`, row},
		{"nested array", `const xs: Awaited<Promise<Row>[]> = missing; xs[0].save()`, nil},
		{"unknown slot", `const x: Parameters<typeof load>[1] = missing; x.save()`, nil},
		{"invalid slot", `const x: Parameters<typeof load>[3] = missing; x.save()`, nil},
		{"unknown key", `const x: Box<Row>["other"] = missing; x.save()`, nil},
		{"filtered", `const x: Omit<Box<Row>,"item">["item"] = missing; x.save()`, nil},
		{"union missing", `const x: (Batch | Box<Row>)["item"] = missing; x.save()`, nil},
		{"unknown input", `const x: ReturnType<typeof missing> = missing; x.save()`, nil},
		{"no index", `const x: Iterable<Row>[number] = missing; x.save()`, nil},
		{"shadow", `type Awaited<T> = Key; const x: Awaited<Promise<Row>> = missing; x.save()`, key},
		{"recursive", `const x: Cycle = missing; x.save()`, nil},
		{"recursive generic", `const x: Loop<Row> = missing; x.save()`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.use+"\n}", tc.want) })
	}
}

// +case=Key aliases resolve in their declaring scope. A filtered constituent
// can supply a callback contract without exposing a removed member.
// +link=component://docs/compiler/analysis.md#类型求值
func TestUtilityMemberKeys(t *testing.T) {
	const model = `export class Row { save() {} }
export class Key { save() {} }
export interface Fields { item: Row; secret: Key; internal: Key }
export type Hidden = "secret" | "internal"
export type RowKey = "item"
export function load(fields: Fields) {}
export interface Task { run(item:Row):void; skip(key:Key):void }`
	const api = `import { Fields, Hidden, RowKey, load, Task, Row } from "../model/items"
export type Public = Omit<Parameters<typeof load>[0], Hidden> & { count:number }
export type Selected = Pick<Fields, RowKey>
export type Filter<T,K extends keyof T> = Omit<T,K>
export type Composed = Omit<Fields, RowKey | Hidden>
export type Cycle = Cycle | "internal"
export type Narrow = Pick<Task, "run"> & { name:string }
export type Config = Omit<Task, RowKey | "skip"> & { name:string }
export function define<T>(cfg:{ use:(value:T)=>void }){}
export function run(cfg:Config){}
export type Returned = ReturnType<() => Pick<Fields, RowKey>>`
	const head = `import type { Public, Selected, Composed, Filter, Cycle, Narrow, Returned } from "../api/list"
import {define,run} from "../api/list"
import type { Fields,Hidden as Private } from "../model/items"
type Hidden="item"
export function use() {
`
	row := []string{"Row.save"}
	for _, tc := range []struct {
		name, expr string
		want       []string
	}{
		{"cross document", `const x:Public=missing;x.item.save();x.secret.save();x.internal.save()`, row},
		{"pick", `const x:Selected=missing;x.item.save();x.internal.save()`, row},
		{"generic keys", `const x:Filter<Fields,Private>=missing;x.item.save();x.secret.save()`, row},
		{"mixed", `const x:Composed=missing;x.item.save();x.secret.save()`, nil},
		{"partial union", `const x:Omit<Fields,"secret"|Unknown>=missing;x.item.save()`, nil},
		{"open string", `const x:Omit<Fields,"secret"|string>=missing;x.item.save()`, nil},
		{"cyclic keys", `const x:Omit<Fields,Cycle>=missing;x.item.save()`, nil},
		{"context", `define<Public>({use:x=>{x.item.save();x.secret.save()}})`, row},
		{"intersection", `const x:Narrow={name:"",run:r=>r.save()}`, row},
		{"filtered callback", `run({name:"",run:r=>r.save(),skip:k=>k.save()})`, row},
		{"return", `const x:Returned=missing;x.item.save();x.internal.save()`, row},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.expr+"\n}", tc.want) })
	}
}
