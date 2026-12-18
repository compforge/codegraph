package semantics_test

import "testing"

// +case=Iteration consumes the yield slot, independently of the return
// and next slots. Only for-await can consume an asynchronous iterable.
// +link=component://docs/analysis.md#迭代与位置投影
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
// +link=component://docs/analysis.md#库签名实例化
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
