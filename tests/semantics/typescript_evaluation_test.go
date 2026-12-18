package semantics_test

import "testing"

// +case=Call targets follow composed type expressions across modules.
// The caller sees only the API and has no import of either concrete class.
// +link=component://docs/analysis.md#类型求值
func TestTypeScriptTypeEvaluation(t *testing.T) {
	const model = `export class Row { save() {} }
export class Key { save() {} }`
	const api = `import { Row, Key } from "../model/items"
export type { Row, Key }
export interface Batch { items: readonly Row[]; pair: [Key, Row]; next: Batch }
export interface Box<T> { item: T; callback: (x:T) => T; read(x:T): Promise<T> }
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
	const head = `import { load, inferred, first, batch, visit, later, overload } from "../api/list"
import type { Batch, Box, Value, Items, Unwrap, Row, Key, Callback, Cycle, Loop, Wrapped } from "../api/list"
export function run(rows:Box<Row>, keys:Box<Key>) {
`
	row, key := []string{"Row.save"}, []string{"Key.save"}
	both := []string{"Key.save", "Row.save"}
	for _, tc := range []struct {
		name, use string
		want      []string
	}{
		{"unknown numeric", `const x: (Row[]|unknown)[number]=missing; x.save()`, nil},
		{"bounded number", `function read<T extends Row[]>(x:T[number]) {x.save()}`, row},
		{"bounded tuple", `function read<T extends [Key,Row]>(x:T[0]) {x.save()}`, key},
		{"bounded key", `function read<T extends Box<Row>>(x:T["item"]) {x.save()}`, row},
		{"overload", `const x: ReturnType<typeof overload> = missing; x.save()`, nil},
		{"filter after projection", `const x: Omit<Value<Box<Row>>, "save">=missing; x.save()`, nil},
		{"parameter guard", `const x: Parameters<typeof first>[0] = missing; x.item.save()`, nil},
		{"function property result", `const x: ReturnType<Box<Row>["callback"]> = missing; x.save()`, row},
		{"function query alias", `type Fn=typeof load;type First<F>=Parameters<F>[0];const x:First<Fn>=missing;x.save()`, key},
		{"nonnullable union", `const x: NonNullable<Row | Key | null> = missing; x.save()`, both},
		{"indexed union", `const x: (Box<Row> | Box<Key>)["item"] = missing; x.save()`, both},
		{"indexed intersection", `const x: (Box<Row> & { name:Key })["item"] = missing; x.save()`, row},
		{"value shadow", `const load=0; const x: Parameters<typeof load>[0] = missing; x.save()`, nil},
		{"parameter utility shadow", `type Parameters<T> = [Row]; const x: Parameters<typeof load>[0] = missing; x.save()`, row},
		{"nested", `const x: Batch["next"]["items"][number] = missing; x.save()`, row},
		{"tuple", `const x: Batch['pair'][0] = missing; x.save()`, key},
		{"tuple number", `const x: Batch["pair"][number] = missing; x.save()`, both},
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
		{"await union", `const x: Awaited<Promise<Row> | Key> = missing; x.save()`, both},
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
		t.Run(tc.name, func(t *testing.T) { checkArrayCalls(t, model, api, head+tc.use+"\n}", tc.want) })
	}
}
