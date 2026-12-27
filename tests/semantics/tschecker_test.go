package semantics_test

import "testing"

// +case=Private fields keep structurally similar map values distinct.
// A guard on the map determines which instantiated method survives.
// +link=component://docs/compiler/analysis.md#库签名实例化
func TestTSCheckerMapPrivate(t *testing.T) {
	const head = `import {A,B} from '../model/items'
export function run(flag:boolean,a:ReadonlyMap<string,A>,b:Map<string,B>){
 const m=flag?a:b; `
	const call = "m.get('k')?.save(0)}"
	both := []string{"A.save", "B.save"}
	for _, tc := range []struct {
		name, arg, body string
		want            []string
	}{
		{"pair", "number", call, both},
		{"unrelated write", "number", call + "\nexport function elsewhere(){const x={n:1};x.n=2}", both},
		{"mismatched", "string", call, nil},
		{"narrowed", "number", "if('set' in m)" + call, []string{"B.save"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := "export class A{private a=1;save(x:number){}} export class B{private b=1;save(x:" + tc.arg + "){}}"
			checkModelCalls(t, model, "", head+tc.body, tc.want)
		})
	}
}

// +case=An independent guard on the selected map restricts which
// source can reach the lookup. In a plain join both value methods
// must accept the call.
// +link=component://docs/compiler/analysis.md#库签名实例化
func TestTSCheckerMapCalls(t *testing.T) {
	const model = `export class A {save(){} onlyA(){}}
export class B {save(k:number){} onlyB(){}}`
	const head = `import {A,B} from '../model/items'
export function run(flag:boolean,a:ReadonlyMap<string,A>,b:Map<string,B>){
 const m=flag?a:b; `
	checkModelCalls(t, model, "", head+"m.get('k')?.save()}", nil)
	checkModelCalls(t, model, "", head+"if('set' in m)m.get('k')?.save(1)}", []string{"B.save"})
}

// +case=An unrelated broken tuple element does not erase a fixed
// awaited rest slot. A possible write, missing slot or unknown spread
// invalidates recovery of that slot.
// +link=component://docs/compiler/analysis.md#迭代与位置投影
func TestTSCheckerAwaitedRest(t *testing.T) {
	const model = "export class Row {save(){}}"
	const head = "import {Row} from '../model/items';export async function run(p:Promise<Row>,k:number){"
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"fixed", "const [, ...tail]=await Promise.all([missing,p]);tail[0].save()", []string{"Row.save"}},
		{"nonzero", "const [...tail]=await Promise.all([missing,p]);tail[1].save()", []string{"Row.save"}},
		{"missing", "const [...tail]=await Promise.all([missing,p]);tail[0].save()", nil},
		{"spread", "const [, ...tail]=await Promise.all([...missing,p]);tail[0].save()", nil},
		{"dynamic", "const [, ...tail]=await Promise.all([missing,p]);tail[k].save()", nil},
		{"alias", "const [, ...tail]=await Promise.all([missing,p]); const copy=tail;copy[0]=missing;tail[0].save()", nil},
		{"shadow", "const [, ...tail]=await Promise.all([missing,p]); {const tail=missing;tail[0].save()}", nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, "", head+tc.body+"}", tc.want) })
	}
}

// +case=An impossible primitive guard must not recover the receiver's
// original annotation through the ordinary call binder.
// +link=component://docs/frontend/typescript.md#成员选择与调用证据
func TestTSCheckerRejectedClass(t *testing.T) {
	const model = "export class Other {save(){}}"
	const head = `import {Other} from "../model/items"
export function use(other:Other){`
	checkModelCalls(t, model, "", head+`if(typeof other==="string")other.save()}`, nil)
	checkModelCalls(t, model, "", head+`if(typeof other==="object")other.save()}`, []string{"Other.save"})
}

// +case=A short circuit protects the whole chain, while an optional
// intermediate property still needs its own guard.
// +link=component://docs/compiler/analysis.md#空值收窄
func TestTSCheckerChain(t *testing.T) {
	const model = "export class Row {save(){}}"
	const head = `import {Row} from "../model/items"
export function use(a:{row:Row}|undefined,b:{row?:Row}|undefined){`
	for _, tc := range []struct {
		expr string
		want []string
	}{
		{"a?.row.save()", []string{"Row.save"}},
		{"b?.row.save()", nil},
		{"b?.row?.save()", []string{"Row.save"}},
		{"(a?.row).save()", nil},
	} {
		t.Run(tc.expr, func(t *testing.T) { checkModelCalls(t, model, "", head+tc.expr+"}", tc.want) })
	}
}

// +case=The selected library overload and the factory body preserve their
// independent origins when other declarations in the same file are partial.
// +link=component://docs/frontend/typescript.md#编译器提供的接收者类型
func TestTSCheckerPartialInputs(t *testing.T) {
	const model = "export class Row { save(){} } export class Total { save(){} }"
	const api = `import {Row,Total} from "../model/items"
export const make=()=>new Row()
export let mutable: {item:Row}=unavailable
export const stable: {item:Row}=unavailable
export function pick(x:Total):Total
export function pick(x:Row):Row
export function pick(x:Total|Row){ return x }`
	const use = `import {make, mutable, stable, pick} from "../api/list"
import type {Row, Total} from "../model/items"
export function run(rows:Row[],seed:Total) {
 const known:typeof stable.item=missing
 const changing:typeof mutable.item=missing
 const ambiguous:ReturnType<typeof pick>=missing
 known.save()
 changing.save()
 ambiguous.save()
 make().save()
 rows.reduce<Total>((sum,item)=>{sum.save(); item.save(); return sum},seed).save()
}`
	checkModelCalls(t, model, api, use, []string{"Row.save", "Row.save", "Row.save", "Total.save", "Total.save"})
}

// +case=An inapplicable recovered signature cannot justify a result,
// even for a member or a reaching copy. A separate unresolved name is local.
// +link=component://docs/frontend/typescript.md#编译器提供的接收者类型
func TestTSCheckerFactoryArguments(t *testing.T) {
	const model = "export class Row { save(){} }"
	const api = `import {Row} from "../model/items"
export function make(n:number){return new Row()}
export class Service { make(n:number){return new Row()} }
export function first<T>(...xs:T[]):T {return xs[0]}`
	const head = `import {make, Service, first} from "../api/list"
import {Row} from "../model/items"
export function run(obj:Service, row:Row){
 const unrelated=missing
 `
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"local", "make(1).save(); obj.make(1).save()", []string{"Row.save", "Row.save"}},
		{"wrong", "make('bad').save(); obj.make('bad').save()", nil},
		{"arity", "make().save(); obj.make(1,2).save()", nil},
		{"copy", "const x=make('bad'); x.save()", nil},
		{"rest", "first(row,row).save()", []string{"Row.save"}},
		{"rest mismatch", "first<Row>(row,2).save()", nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.body+"\n}", tc.want) })
	}
}

// +case=The last store to a numeric key is identified by binding and
// reachability. A later invalid store cannot retroactively change an access.
// +link=component://docs/compiler/analysis.md#表达式类型
func TestTSCheckerIndexStores(t *testing.T) {
	const model = "export class Row { save(){} }"
	const head = "import {Row} from '../model/items'; export function run(rows:Row[], flag:boolean) {let i=0; "
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"replaced", "i=missing; i=1; rows[i].save()", []string{"Row.save"}},
		{"later", "rows[i].save(); i='s'", []string{"Row.save"}},
		{"shadow", "function other(){let i=0;i='s'} rows[i].save()", []string{"Row.save"}},
		{"joined", "if(flag)i='s'; rows[i].save()", nil},
		{"back edge", "while(flag){ rows[i].save(); i+='s' }", nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, "", head+tc.body+"}", tc.want) })
	}
}
