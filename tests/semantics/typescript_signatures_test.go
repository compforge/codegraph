package semantics_test

import "testing"

// +case=Repository signatures and library signatures preserve the selected
// type through the same nested applications, with no library declarations.
// +link=component://docs/compiler/analysis.md#库签名实例化
func TestTypeScriptSignatures(t *testing.T) {
	const model = `export class Row { save() {} }
export class Other { save() {} }`
	const api = `import { Row, Other } from "../model/items"
export type { Row, Other }
export type Table<T> = Readonly<Record<string, T>>
export interface Dict<T> { readonly [key: string]: T }
export type Positions<T> = { [key: number]: T }
export class Repo<T> {
  find(key: string): T { throw 0 }
  select<U>(fn: (row: T) => U): U { throw 0 }
}
export function repo() { return new Repo<Row>() }
export function rows(): Table<Row> { throw 0 }
export function named(): Record<"a" | "b", Row> { throw 0 }
export function dict(): Dict<Other> { throw 0 }
export function positions(): Positions<Other> { throw 0 }
export function pairs(): Map<Other,Row> { throw 0 }
export function get<T>(xs: Record<string,T>, key: string): T {return xs[key]}
export function collect<T>(xs: {[key:string]: T}): T[] {throw 0}
export function convert(row: Row): Other {throw 0}`
	const head = `import {rows, named, dict, positions, repo, pairs, get, collect, convert, Repo, Table, Dict} from "../api/list"
import type { Row, Other } from "../api/list"
export function run(key:string, index:number, opaque:unknown) {
	const table=rows();
`
	row, other := []string{"Row.save"}, []string{"Other.save"}
	for _, tc := range []struct {
		name, use string
		want      []string
	}{
		{"class", "repo().find(key).save()", row},
		{"method scopes", "repo().select<Other>(r => {r.save();return convert(r)}).save()", []string{"Other.save", "Row.save"}},
		{"inferred method", "repo().select(r => convert(r)).save()", other},
		{"named callback", "repo().select(convert).save()", other},
		{"identity callback", "repo().select(r=>r).save()", row},
		{"unknown callback", "repo().select(r=>opaque).save()", nil},
		{"map", "pairs().get(dict()[key])?.save()", row},
		{"open", "table[key].save()", row},
		{"dot", "table.someName.save()", row},
		{"literal", "table['item'].save()", row},
		{"inline", "const x:{[key:string]: Row} = missing; x[key].save()", row},
		{"interface", "dict()[key].save()", other},
		{"named before open", "const x:{entry: Row} & Record<string, never>=missing; x.entry.save()", row},
		{"open before named", "const x:Record<string, Other> & {entry: Row}=missing; x['entry'].save()", row},
		{"nested index", "const x:({n:number} & Dict<Other>) & {entry: Row}=missing; x.entry.save()", row},
		{"other key", "const x:{entry: Row} & Record<string, Other>=missing; x.other.save()", other},
		// +case=Both finite keys contribute to the entry type. Distinct methods cannot establish one call.
		{"finite overlap", "const x:{entry: Row} & Record<'entry', Other>=missing; x.entry.save()", nil},
		{"finite shared declaration", "const x:{entry:Row} & Record<'entry', Row>=missing; x.entry.save()", row},
		{"deferred open", "type K=string; const x:{entry:Row} & Record<K,Other>=missing; x.entry.save()", row},
		{"deferred finite", "type K='entry'|'next'; const x:{entry:Row} & Record<K,Other>=missing; x.entry.save()", nil},
		{"deferred unique key", "type K='entry'|'next'; const x:{entry:Row} & Record<K,Other>=missing; x.next.save()", other},
		{"deferred miss", "type K='next'; const x:{entry:Row} & Record<K,Other>=missing; x.entry.save()", row},
		{"union retains index", "const x:{entry: Row} | Record<string, Other>=missing; x.entry.save()", nil},
		{"union shared declaration", "const x:{entry: Row} | Record<string, Row>=missing; x.entry.save()", row},
		{"explicit member", "const x:{[key:string]:Row | Other; a:Row}=missing; x.a.save()", row},
		{"number", "positions()[index].save()", other},
		{"literal number", "positions()[0].save()", other},
		{"wrong key", "positions()[key].save()", nil},
		{"missing key", "table[opaque].save()", nil},
		{"finite", "named().a.save()", row},
		{"finite other", "named()['other'].save()", nil},
		{"finite dynamic", "named()[key].save()", nil},
		{"type index", "const item:Table<Row>[string]=missing; item.save()", row},
		{"type literal", "const item:Table<Row>['a']=missing; item.save()", row},
		{"type number", "const item:Record<number, Row>[number]=missing; item.save()", row},
		{"values", "for (const item of Object.values(table)) item.save()", row},
		{"values alias", "Object.values(dict()).map(x=>x.save())", other},
		{"find", "Object.values(table).find(x=>true)?.save()", row},
		{"finite values", "Object.values(named())[0].save()", row},
		{"entries", "for (const [k,item] of Object.entries(table)) {item.save(); table[k].save()}", []string{"Row.save", "Row.save"}},
		{"keys", "for (const k of Object.keys(table)) table[k].save()", row},
		{"independent keys", "for (const k of Object.keys(opaque)) table[k].save()", row},
		{"independent entry key", "for (const [k,v] of Object.entries(opaque)) {table[k].save(); v.save()}", row},
		{"missing argument", "for (const k of Object.keys()) table[k].save()", nil},
		{"shadowed entries", "{const Object=missing; for(const [k] of Object.entries(opaque))table[k].save()}", nil},
		{"nested", "Object.entries(table).map(([,r])=>convert(r))[0].save()", other},
		{"library nested generic", "const xs:Map<string,Table<Row>>=missing; Object.values(xs.get(key)!)[0].save()", row},
		{"custom get", "get(table,key).save()", row},
		{"custom collect", "collect(dict())[0].save()", other},
		{"unknown", "Object.values(opaque)[0].save()", nil},
		{"shadowed global", "{ const Object = missing; Object.values(table)[0].save() }", nil},
		{"shadowed record", "{ type Record<K,V>={other:Other}; const d:Record<string,Row>=missing; d[key].save() }", nil},
		{"array third parameter", "Object.values(table).map((x,i,all)=>all[i].save())", row},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.use+"\n}", tc.want) })
	}
}

// +case=An imported key can be opaque while a local dictionary still constrains
// every successful read. A missing local type or an excluded key is not evidence.
// +link=component://docs/compiler/analysis.md#索引签名
func TestTypeScriptOpaqueIndex(t *testing.T) {
	const model = `export class Row { save() {} }
export class Other { save() {} }`
	const api = `import { Row, Other } from "../model/items"
import type { Identity } from "external-sdk"
export type { Row, Other }
export type Table<T> = Readonly<Record<string, T>>
export interface Entry extends Omit<Identity, "secret" | "id"> { enabled: boolean }
export interface Selected extends Pick<Identity, "name"> {}
export interface Box { rows: Table<Row> }`
	const head = `import type { Entry, Selected, Table, Row, Other, Box } from "../api/list"
import { token, type Identity } from "external-sdk"
import { absent } from "./missing"
import { alias } from "@/missing"
export function run(entry: Entry, selected: Selected, key: Identity, rows: Table<Row>, boxes: Table<Box>) {
`
	row := []string{"Row.save"}
	for _, tc := range []struct {
		name, use string
		want      []string
	}{
		{"import", "rows[token]?.save()", row},
		{"parameter", "rows[key]?.save()", row},
		{"member", "rows[key.name]?.save()", row},
		{"omitted base", "rows[entry.name]?.save()", row},
		{"picked base", "rows[selected.name]?.save()", row},
		{"nested", "boxes[entry.name]?.rows[token]?.save()", row},
		{"omitted key", "rows[entry.secret]?.save()", nil},
		{"not picked", "rows[selected.secret]?.save()", nil},
		{"override", "rows[entry.enabled]?.save()", nil},
		{"shadowed", "{ const token = false; rows[token]?.save() }", nil},
		{"missing", "rows[missing]?.save()", nil},
		{"missing relative", "rows[absent]?.save()", nil},
		{"project alias", "rows[alias]?.save()", nil},
		{"shadowed type", "function inner<Identity>(name:Identity){ rows[name]?.save() }", nil},
		{"inline", "const t:{[k:string]:Row}=raw; t[token]?.save()", row},
		{"generic base", "interface Keys<K extends string> extends Pick<Identity,K>{}; const x:Keys<'name'>=raw; rows[x.name]?.save()", row},
		{"unknown", "const x:unknown=token; rows[x]?.save()", nil},
		{"finite", "const t:Record<'a'|'b',Row>=raw; t[token]?.save()", nil},
		{"absent intermediate key", "const t:Record<string,'a'>=raw; rows[t[token]]?.save()", nil},
		{"unknown value", "const t:Record<string,unknown>=raw; t[token]?.save()", nil},
		{"numeric", "const t:Record<number,Row>=raw; t[token]?.save()", nil},
		{"mixed", "const t:{[k:string]:Row|Other; fixed:Other}=raw; t[token]?.save()", nil},
		{"multiple", "const t:{[k:string]:Row|Other; [n:number]:Other}=raw; t[token]?.save()", nil},
		{"local literal", "const t:{[k:string]:Row|Other; fixed:Other}=raw; const k='fixed' as const; t[k].save()", []string{"Other.save"}},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.use+"\n}", tc.want) })
	}
}
