package semantics_test

import "testing"

// +case=Iteration consumes the yield slot, independently of the return
// and next slots. Only for-await can consume an asynchronous iterable.
// +link=component://docs/compiler/analysis.md#迭代与位置投影
func TestTypeScriptAsyncIteration(t *testing.T) {
	const model = `export class Row { save() {} }
export class End { save() {} }`
	const api = `import { Row, End } from "../model/items"
export type { Row, End }
export async function* stream(): AsyncGenerator<Row, End, unknown> { throw 0 }
export class Source { async *read(): AsyncGenerator<Row> { throw 0 } }
export function* rows(): Generator<Row, End, unknown> { throw 0 }`
	const head = `import { stream, Source, rows } from "../api/list"
import type { Row, End } from "../api/list"
export async function run(src: Source, pairs: AsyncIterable<[End, Row]>, queue: Promise<Row>[]) {
`
	row := []string{"Row.save"}
	for _, tc := range []struct {
		name, use string
		want      []string
	}{
		{"function", "for await (const x of stream()) x.save()", row},
		{"method", "for await (const x of src.read()) x.save()", row},
		{"tuple", "for await (const [, x] of pairs) x.save()", row},
		{"sync fallback", "for await (const x of queue) x.save()", row},
		{"mixed protocols", "const xs: AsyncIterable<Row> | Row[] = missing; for await (const x of xs) x.save()", row},
		{"mixed sync", "const xs: AsyncIterable<Row> | Row[] = missing; for (const x of xs) x.save()", nil},
		{"mixed unknown", "const xs: AsyncIterable<Row> | End = missing; for await (const x of xs) x.save()", nil},
		{"async promises", "const xs: AsyncIterableIterator<Promise<Row>> = missing; for await (const x of xs) x.save()", row},
		{"sync generator", "for (const x of rows()) x.save()", row},
		{"sync loop", "for (const x of stream()) x.save()", nil},
		{"sync spread", "[...stream()][0].save()", nil},
		{"unawaited", "for (const x of queue) x.save()", nil},
		{"shadowed", "interface AsyncIterable<T> {}; const xs: AsyncIterable<Row> = missing; for await (const x of xs) x.save()", nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.use+"\n}", tc.want) })
	}
}

// +case=Each collection call owns its type arguments. Narrowing and
// reduction must preserve the receiver type of other callback parameters.
// +link=component://docs/compiler/analysis.md#库签名实例化
func TestTypeScriptCollectionSignatures(t *testing.T) {
	const model = `export class Row { save() {} onlyA() {} }
export class Other { save() {} }
export class Total { save() {} }`
	const api = `import { Row, Other, Total } from "../model/items"
export { Total }
export type { Row, Other }
export function isRow(x: unknown): x is Row { return x instanceof Row }
export function valid(x: unknown): boolean { return true }
export function second(x: unknown, i: unknown): i is Row { return false }`
	const head = `import { isRow, valid, second, Total } from "../api/list"
import type { Row, Other } from "../api/list"
export function run(xs: (Row | Other)[], rows: Row[], seed: Total, groups: { items: Row[] }[]) {
`
	row, total := []string{"Row.save"}, []string{"Total.save"}
	for _, tc := range []struct {
		name, use string
		want      []string
	}{
		{"predicate", "for (const x of xs.filter(isRow)) x.onlyA()", []string{"Row.onlyA"}},
		{"alias", "const test = isRow; xs.filter(test)[0].save()", row},
		{"inline", "xs.filter((v): v is Row => valid(v))[0].save()", row},
		{"find", "xs.find(isRow)?.save()", row},
		{"local predicate", "const keep = (x: unknown): x is Row => true; xs.filter(keep)[0].save()", row},
		{"unknown predicate", "rows.find((v): v is Missing => true)?.save()", row},
		{"alias predicate", "type Selected = Row; xs.filter((v): v is Selected => true)[0].save()", row},
		{"boolean", "xs.filter(valid)[0].onlyA()", nil},
		{"wrong slot", "xs.filter(second)[0].onlyA()", nil},
		{"chain", "xs.filter(isRow).map(x => [x]).flatMap(list => list).sort((a,b) => a.save())[0].save()", []string{"Row.save", "Row.save"}},
		{"nested map", "groups.flatMap(g => g.items.map(item => ({item}))).sort((a,b) => a.item.save())[0].item.save()", []string{"Row.save", "Row.save"}},
		{"mapped spread", "const sets: { items: {row?:Row}[] }[] = missing; sets.flatMap(g => g.items.map(item => ({...item, id: 1}))).sort((a,b) => a.row?.save())[0].row?.save()", []string{"Row.save", "Row.save"}},
		{"optional override", "const item: {row?:Row} = missing; const copy = {...item}; const obj = {row:seed,...copy}; obj.row.save()", nil},
		{"explicit accumulator", "rows.reduce<Total>((a,x) => { a.save(); x.save(); return a }, missing).save()", []string{"Row.save", "Total.save", "Total.save"}},
		{"inferred seed", "rows.reduce((a,x) => {a.save(); return a}, seed).save()", []string{"Total.save", "Total.save"}},
		{"right", "rows.reduceRight((a,x)=>a, new Total()).save()", total},
		{"initial element", "rows.reduce((a,x)=>{a.save(); return x})", row},
		{"no seed", "rows.reduce((a,x)=>a).save()", row},
		{"unknown seed", "rows.reduce((a,x)=>{x.save(); return a}, missing).save()", row},
		{"spread seed", "rows.reduce((a,x)=>a, ...args).save()", nil},
		{"independent calls", "rows.reduce((a,x)=>a,seed).save(); rows.reduce((a,x)=>a,rows[0]).save()", []string{"Row.save", "Total.save"}},
		{"unknown explicit", "rows.reduce<Missing>((a,x)=>a, seed).save()", nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.use+"\n}", tc.want) })
	}
}

// +case=A container can be known before its element. The tested load
// acquires an array shape and a separate predicate supplies the element.
// +link=component://docs/compiler/analysis.md#部分类型信息
func TestTypeScriptPartialTypes(t *testing.T) {
	const model = `export class Row { save() {} }`
	const api = `import { Row } from "../model/items"
export function isRow(value: unknown): value is Row { return value instanceof Row }
export function valid(value: unknown): boolean { return true }
export function keep<T>(values: T[]): T[] { return values }
export type Input = unknown
export type Batch = ReadonlyArray<Input>
export function load(): Promise<Batch> { throw 0 }`
	const head = `import { isRow, valid, keep, load, Input, Batch } from "../api/list"
import { Row } from "../model/items"
export async function run(items: unknown[], input: Input, data: Record<string, unknown>,
  rows: Row[], nested: unknown[][], batch: Batch, flag:boolean) {
`
	row := []string{"Row.save"}
	for _, tc := range []struct {
		name, use string
		want      []string
	}{
		{"filter", `for (const item of items.filter(isRow)) item.save()`, row},
		{"predicate only", `items.filter(valid).find(isRow)?.save()`, row},
		{"read only alias", `batch.find(isRow)?.save()`, row},
		{"generic", `keep(items).filter(isRow)[0].save()`, row},
		{"nested", `nested[0].filter(isRow)[0].save()`, row},
		{"await", `(await load()).find(isRow)?.save()`, row},
		{"mapping", `items.map(() => new Row())[0].save()`, row},
		{"map value", `const map:Map<string,unknown[]> = missing; map.get("items")?.find(isRow)?.save()`, row},
		{"no predicate", `items.filter(valid)[0].save()`, nil},
		{"missing input", `const missingItems:Missing[] = missing; missingItems.filter(isRow)[0].save()`, nil},
		{"guard", `if (Array.isArray(input)) input.filter(isRow)[0].save()`, row},
		{"guarded field", `if (!Array.isArray(data.items)) return; data.items.filter(isRow)[0].save()`, row},
		{"guard preserves elements", `if (Array.isArray(rows)) rows[0].save()`, row},
		{"guard alone", `if (Array.isArray(input)) input[0].save()`, nil},
		{"no guard", `input.filter(isRow)[0].save()`, nil},
		{"negative", `if (!Array.isArray(input)) input.filter(isRow)[0].save()`, nil},
		{"join", `if (Array.isArray(input)) {} input.filter(isRow)[0].save()`, nil},
		{"different path", `if (Array.isArray(data.items)) data.other.filter(isRow)[0].save()`, nil},
		{"assignment", `if (Array.isArray(input)) { input=data; input.filter(isRow)[0].save() }`, nil},
		{"field store", `if (Array.isArray(data.items)) { data.items=input; data.items.filter(isRow)[0].save() }`, nil},
		{"shadowed", `const Array={isArray(x:unknown){return true}}; if(Array.isArray(input)) input.filter(isRow)[0].save()`, nil},
		{"other guard", `if (other.isArray(input)) input.filter(isRow)[0].save()`, nil},
		{"top union", `const x:Row[] | unknown = input; x.filter(isRow)[0].save()`, nil},
		{"top intersection", `const x:Row[] & unknown = rows; x[0].save()`, row},
		{"partial union", `(flag ? rows : items).filter(isRow)[0].save()`, row},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.use+"\n}", tc.want) })
	}
}

// +case=Each branch owns its own type arguments. A member absent from
// one result cannot be recovered from the other result alone.
// +link=component://docs/compiler/analysis.md#库签名实例化
func TestLibraryReceiverAlternatives(t *testing.T) {
	const model = `export class Row {save() {} onlyA() {}}
export class Other {save() {}}`
	const api = `import {Row} from "../model/items"
export async function load(): Promise<ReadonlyMap<string,Row>> {throw 0}`
	const head = `import {Row,Other} from "../model/items"
import {load} from "../api/list"
export async function use(a:ReadonlyMap<string,Row> | undefined,b:Map<string,Other>,flag:boolean){
`
	both := []string{"Other.save", "Row.save"}
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"awaited fallback", "const values=a ?? await load(); values.get('k')?.save()", []string{"Row.save"}},
		{"different arguments", "const values=flag?a!:b; values.get('k')?.save()", both},
		{"nested", "const values=flag?b:(a ?? await load()); values.get('k')?.save()", both},
		{"partial member", "const values=flag?a!:b; values.get('k')?.onlyA()", nil},
		{"unknown argument", "const x:Map<string,Missing>=missing; const values=flag?b:x; values.get('k')?.save()", nil},
		{"mixed receiver", "const values=flag?b:{get:missing}; values.get('k')?.save()", nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.body+"\n}", tc.want) })
	}
}

// +case=An iterable supplies the mapper input. The mapped element has its
// own type, even when a later callback destructures a nested object.
// +link=component://docs/compiler/analysis.md#库签名实例化
func TestIterationCallbackInputs(t *testing.T) {
	const model = `export class Row {save() {}}
export class Other {save() {}}`
	const api = `import {Row, Other} from "../model/items"
export type {Row,Other}
export function rows():ReadonlySet<Row> {throw 0}
export function entries():Iterable<{item:Row}> {throw 0}
export function convert(x:Row):Other {throw 0}`
	const head = `import {Row, Other, rows, entries, convert} from "../api/list"
export function run(items:Row[], others:Other[], name:string, flag:boolean) {
`
	row, other := []string{"Row.save"}, []string{"Other.save"}
	for _, tc := range []struct {
		name, use string
		want      []string
	}{
		{"set constructor", "[...new Set(items)][0].save()", row},
		{"set values", "for(const x of rows().values()) x.save()", row},
		{"set entries", "for(const [k,v] of new Set<Row>().entries()){k.save();v.save()}", []string{"Row.save", "Row.save"}},
		{"set callback", "rows().forEach((a,b)=>{a.save();b.save()})", []string{"Row.save", "Row.save"}},
		{"no set subscript", "new Set(items)[0].save()", nil},
		{"shadowed constructor", "class Set {constructor(xs:Row[]) {}}; [...new Set(items)][0].save()", nil},
		{"shadowed type", "type Set<T>={}; const s:Set<Row>=missing; [...s][0].save()", nil},
		{"copy", "Array.from(rows())[0].save()", row},
		{"mapper context", "Array.from(entries(), ({item})=>item.save())", row},
		{"nested mapper", "Array.from(entries(), ({item})=>({nested:{item}})).map(({nested:{item}})=>item.save())", row},
		{"mapped output", "Array.from(items,convert)[0].save()", other},
		{"written slots", "Array.from<Row,Other>(items, x=>{x.save();return missing})[0].save()", []string{"Other.save", "Row.save"}},
		{"index", "Array.from({length:3}, (_,i)=>items[i])[0].save()", row},
		{"independent result", "Array.from({length:3},(_,i)=>i+1).flatMap(n=>items.map(item=>({item,n}))).map(({item})=>item.save())", row},
		{"missing callback", "items.map()[0].save()", nil},
		{"uncertain addition", "items[missing+1].save()", nil},
		{"numeric addition", "items[1+1].save()", row},
		{"concatenation", "const t:Record<string,Row>=missing;t[name+'x'].save()", row},
		{"unknown mapper", "Array.from(items,x=>missing(x))[0].save()", nil},
		{"spread", "Array.from(items,...missing)[0].save()", nil},
		{"async input", "const src:AsyncIterable<Row>=missing; Array.from(src)[0].save()", nil},
		{"shadowed static", "const Array={from:(xs:Row[])=>others}; Array.from(items)[0].save()", other},
		{"trim and deduplicate", "const keys=[...new Set([name].map(x=>x.trim()))];keys.flatMap(k=>items.map(item=>({item,k}))).map(({item})=>item.save())", row},
		{"string array", "const byName:Record<string,Row>=missing; ['a','b'].map(k=>byName[k].save())", row},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.use+"\n}", tc.want) })
	}
}

// +case=An array index needs a number on every reaching path, including
// the loop back edge. String concatenation can select a dictionary key.
// +link=component://docs/compiler/analysis.md#表达式类型
func TestNumericExpressions(t *testing.T) {
	const model = `export class Row { save() {} }`
	const api = `export function offset():number { return 1 }`
	const head = `import {Row} from "../model/items"
import {offset} from "../api/list"
export function run(rows:Row[], dict:Record<string,Row>, start:number, step:number, key:string, flag:boolean) {
`
	row := []string{"Row.save"}
	for _, tc := range []struct {
		name, use string
		want      []string
	}{
		{"sum", "rows[start + offset()].save()", row},
		{"product", "rows[(start * step) % rows.length].save()", row},
		{"difference", "rows[rows.length - 1].save()", row},
		{"division", "rows[(start / step) ** 2].save()", row},
		{"string", "dict[key + start].save()", row},
		{"concatenation", "rows[key + start].save()", nil},
		{"unknown", "rows[missing + start].save()", nil},
		{"bigint", "rows[2n * 3n].save()", nil},
		{"mixed", "rows[(flag ? start : key) + 1].save()", nil},
		{"adjacent", "for(let i=0;i<rows.length-1;i+=1){rows[i].save();rows[i+1].save()}", []string{"Row.save", "Row.save"}},
		{"increment", "for(let i=0;i<rows.length;i++) rows[i].save()", row},
		{"decrement", "for(let i=rows.length-1;i>=0;--i) rows[i].save()", row},
		{"step", "for(let i=start;i<rows.length;i+=step) rows[i].save()", row},
		{"string step", "for(let i=0;flag;i+=key) rows[i].save()", nil},
		{"unknown write", "for(let i=0;flag;i++){if(flag)i=missing; rows[i].save()}", nil},
		{"conflicting write", "for(let i=0;flag;i++){rows[i].save(); if(flag)i=key}", nil},
		{"capture", "for(let i=0;flag;i++){function replace(){ i=key }; rows[i].save()}", nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.use+"\n}", tc.want) })
	}
}

// +case=Copying one indexed source preserves its element type for
// enumeration. A different field or an unresolved spread can change it.
// +link=component://docs/compiler/analysis.md#索引签名
func TestSpreadEnumeration(t *testing.T) {
	const model = `export class Row {save() {}}
export class Other {save() {}}`
	const api = `import {Row,Other} from "../model/items"
export type {Row, Other}
export function copy<T>(source:Record<string,T>){return {...source}}`
	const head = `import {Row, Other, copy} from "../api/list"
export function run(rows:Record<string,Row>, other:Other) {
`
	row := []string{"Row.save"}
	for _, tc := range []struct {
		name, use string
		want      []string
	}{
		{"empty fallback", "const t:Record<string,Row>|undefined=missing; for(const x of Object.values(t??{}))x.save()", row},
		{"empty branch", "Object.entries(flag?{}:rows).map(([,x])=>x.save())", row},
		{"typed alternatives", "const t:Record<number,Row>=missing;Object.values(flag?t:rows).map(x=>x.save())", row},
		{"extra branch", "Object.values(rows??{other}).map(x=>x.save())", nil},
		{"computed branch", "Object.entries(rows??{[key]:other}).map(([,x])=>x.save())", nil},
		{"aliased fallback", "const t={};t.x=other;Object.values(rows??t).map(x=>x.save())", nil},
		{"copy", "const t={...rows}; Object.values(t).map(x=>x.save())", row},
		{"nested", "const t={...rows}; Object.entries({...t}).map(([,x])=>x.save())", row},
		{"generic", "Object.values(copy<Row>(rows)).map(x=>x.save())", row},
		{"extra", "Object.values({...rows, other}).map(x=>x.save())", nil},
		{"multiple", "Object.values({...rows,...unknown}).map(x=>x.save())", nil},
		{"cycle", "const t={...t};Object.values(t).map(x=>x.save())", nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.use+"\n}", tc.want) })
	}
}
