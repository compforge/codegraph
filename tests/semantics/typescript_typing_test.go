package semantics_test

import "testing"

// +case=The declaration, expression result and expected callback types can
// name different symbols. Verify the selected owner at both inference levels.
// +link=component://docs/compiler/analysis.md#表达式类型
func TestExpressionTyping(t *testing.T) {
	const model = `export class Row { save() {} }
export class Other { save() {} }`
	const api = `import { Row, Other } from "../model/items"
export type { Row, Other }
export interface Box<T> { item: T }
export interface Handler<T> { run: (x:T)=>void }
export interface A { tag: "a"; item: Row }
export interface B { alt: Other }
export interface Maybe { tag?: "a"; item: Row }
export type Patch<T> = Partial<Box<T>>
export function first() { return new Row() }
export function second() { return new Other() }
export function read(data:unknown) { return data as Patch<Row> }
export const pair = [first(),second()] as const
export const choice = {item: first()} satisfies Box<Row|Other>`
	const head = `import {first,second,read,pair,choice} from "../api/list"
import type {Row,Other,Box,Handler,A,B,Maybe,Patch} from "../api/list"
export function run(raw:unknown, flag:boolean) {
`
	row, other := []string{"Row.save"}, []string{"Other.save"}
	for _, tc := range []struct {
		name, use string
		want      []string
	}{
		{"cast", "const x = raw as Row; x.save()", row},
		{"cast chain", "(raw as unknown as Other).save()", other},
		{"comment", "(raw /* before */ as /* target */ Row).save()", row},
		{"nullable", "(raw as Row | undefined)?.save()", row},
		{"inline imported target", "type Row = Other; (raw as import('../model/items').Row).save()", row},
		{"inline generic", "(raw as import('../api/list').Box<Other>).item.save()", other},
		{"missing imported target", "(raw as import('../missing').Row).save()", nil},
		{"nested", "(raw as Box<Other[]>).item[0].save()", other},
		{"asserted function result", "read(raw).item?.save()", row},
		{"unresolved target", "(first() as Missing).save()", nil},
		{"explicit annotation", "const x: Other = first() as Row; x.save()", other},
		{"satisfies preserves operand", "choice.item.save()", row},
		{"satisfies unknown", "(raw satisfies Row).save()", nil},
		{"satisfies callback", "const fn = ((x)=>x.save()) satisfies (x: Row)=>void", row},
		{"satisfies object", "const handlers = {run: x=>x.save()} satisfies Handler<Row>", row},
		{"satisfies tuple", "const xs=[first(),second()] satisfies [Row|Other,Row|Other]; xs[1].save()", other},
		{"const satisfies", "const handlers={run:x=>x.save()} as const satisfies Handler<Row>", row},
		{"satisfies method", "const handlers = {run(x){x.save()}} satisfies Handler<Other>", other},
		{"asserted callback", "const fn = ((x)=>x.save()) as (x: Other)=>void", other},
		{"explicit parameter", "const fn = ((x:Other)=>x.save()) satisfies (x: Row)=>void", other},
		{"const tuple", "pair[1].save()", other},
		{"unknown slot", "const xs=[raw,first()] as const; xs[1].save()", row},
		{"const index", "const i=1 as const; pair[i].save()", other},
		{"tuple bounds", "pair[2].save()", nil},
		{"nested const", "const obj={xs:[first(),second()]} as const; obj.xs[0].save()", row},
		{"const key", "const key='a' as const; const dict=raw as Record<'a'|'b',Row>; dict[key].save()", row},
		{"const missing key", "const key='c' as const; const dict=raw as Record<'a'|'b',Row>; dict[key].save()", nil},
		{"const tag alternatives", "const x=flag ? {tag:'a',item:first()} as const : raw ? {tag:'b',item:first()} as const : {tag:'c',item:second()} as const; if(x.tag==='a'||x.tag==='b') x.item.save()", row},
		{"asserted tag alternatives", "const x=raw as A|{tag:'b'|'c',item:Other}; if(x.tag==='b'||x.tag==='c') x.item.save()", other},
		{"const discriminant", "const x=flag ? {tag:'a',item:first()} as const : {tag:'b',item:second()} as const; if(x.tag==='a') x.item.save()", row},
		{"partial", "(raw as Partial<A>).item?.save()", row},
		{"required", "(raw as Required<Maybe>).item.save()", row},
		{"partial spread", "const x={item:second(),...raw as Partial<A>}; x.item.save()", nil},
		{"required spread", "const x={item:second(),...raw as Required<Partial<A>>}; x.item.save()", row},
		{"outer partial", "const x={item:second(),...raw as Partial<Required<A>>}; x.item.save()", nil},
		{"partial negative branch", "const x=raw as Partial<A>|B; if(!('tag' in x)) x.alt.save()", nil},
		{"required negative branch", "const x=raw as Required<Maybe>|B; if(!('tag' in x)) x.alt.save()", other},
		{"narrow twice", "const x=raw as Partial<A>|B; if ('item' in x) {if (!('tag' in x)) x.item?.save()}", row},
		{"partial union", "const x=raw as Partial<A|B>; if(!('tag' in x)) x.alt?.save()", nil},
		{"required union", "const x=raw as Required<Maybe|B>; if(!('tag' in x)) x.alt.save()", other},
		{"partial unrelated scope", "{type Required<T>={item:Other}; const x=raw as Required<A>; x.item.save()} (raw as Required<A>).item.save()", []string{"Other.save", "Row.save"}},
		{"partial literal", "const x=raw as Partial<A>|{tag:'b',alt:Other}; if(x.tag!=='a') x.alt.save()", nil},
		{"required literal", "const x=raw as Required<Maybe>|{tag:'b',alt:Other}; if(x.tag!=='a') x.alt.save()", other},
		{"omitted", "const x=raw as Required<Omit<Maybe,'item'>>; x.item.save()", nil},
		{"shadowed", "type Partial<T>={item:Other}; const x=raw as Partial<A>; x.item.save()", other},
		{"independent uses", "const a=raw as Patch<Row>; const b=raw as Patch<Other>; a.item?.save();b.item?.save()", []string{"Other.save", "Row.save"}},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.use+"\n}", tc.want) })
	}
}
