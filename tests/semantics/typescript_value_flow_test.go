package semantics_test

import "testing"

// +case=Receiver types follow the values reaching each read, including
// across a throwing call, a loop back edge and a copy made before a write.
// +link=component://docs/compiler/analysis.md#局部值流
func TestTypeScriptLocalValueFlow(t *testing.T) {
	const model = `export class Row { save() {} onlyA() {} }
export class Other { save() {} }`
	const api = `import { Row, Other } from '../model/items'
export async function load(): Promise<Row> { return new Row() }
export function other(): Other { return new Other() }
export async function box(): Promise<{row: Row} | undefined> { throw 0 }`
	const head = `import { Row } from '../model/items'
import { load, other, box } from '../api/list'
export async function use(flag: boolean) { `
	row, other := []string{"Row.save"}, []string{"Other.save"}
	both := []string{"Other.save", "Row.save"}
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"initializer", "let x = await load(); x.save()", row},
		{"assignment", "let x; x = await load(); x.save()", row},
		{"overwrite", "let x = new Row(); x = other(); x.save()", other},
		{"copy", "let x = await load(); let y = (x); x = other(); y.save()", row},
		{"before and after", "let x = other(); const first = x; x = await load(); first.save(); x.save()", both},
		{"shadow", "let x = await load(); { let x = other(); x.save() } x.save()", both},
		{"return", "let x; if(flag) x = await load(); else return; x.save()", row},
		{"join", "let x; if(flag) x = await load(); else x = other(); x.save()", both},
		{"same type", "let x = await load(); if(flag) x = new Row(); x.save()", row},
		{"partial member", "let x = await load(); if(flag) x = other(); x.onlyA()", nil},
		{"loop", "let x = await load(); while(flag) { x.save(); x = other() }", both},
		{"break", "let x; for(;;) { x = other(); break } x.save()", other},
		{"catch returns", "let x; try { x = await box() } catch { return } if(!x) return; const {row} = x; row.save(); x.row.save()", []string{"Row.save", "Row.save"}},
		{"catch continues", "let x; try { x = await load() } catch {} x.save()", nil},
		{"finally", "let x; try { x = await load() } finally { x = other() } x.save()", other},
		{"missing arm", "let x; if(flag) x = other(); x.save()", nil},
		{"unresolved arm", "let x = other(); if(flag) x = missing(); x.save()", nil},
		{"unknown overwrite", "let x = new Row(); x = missing(); x.save()", nil},
		{"mutable pattern", "let {row} = await box(); row.save()", row},
		{"renamed write", "let {row:x} = await box(); x.save(); x=other(); x.save()", both},
		{"mutable join", "let {row:x} = await box(); if(flag) x=other(); x.save()", both},
		{"unknown write", "let {row:x} = await box(); x=missing(); x.save()", nil},
		{"captured pattern write", "let {row} = await box(); function clear(){row=missing()} clear(); row.save()", nil},
		{"nested let", "let {item:{row:x}} = {item:await box()}; x.save()", row},
		{"tuple write", "let [x] = [new Row()] as const; x.save(); x=other(); x.save()", both},
		{"destructuring assignment", "let x = other(); ({x} = missing()); x.save()", nil},
		{"conditional default", "let x = other(); const {y = (x = new Row())} = missing(); x.save()", both},
		{"unrelated fallback", "let x = other(); const y = option ?? defaultValue(); x.save()", other},
		{"nullish assignment fallback", "let x = other(); option ??= (x = new Row()); x.save()", both},
		{"nullish assignment result", "let x = flag ? other() : undefined; (x ??= new Row()).save()", both},
		{"nullish assignment join", "let x = flag ? other() : undefined; x ??= new Row(); x.save()", both},
		{"conditional fallback", "let x = other(); option ?? (x = new Row()); x.save()", both},
		{"fallback may skip write", "let x; option ?? (x = new Row()); x.save()", nil},
		{"short circuit", "let x = other(); flag && (x = new Row()); x.save()", both},
		{"explicit type", "let x: Row = missing(); x.save()", row},
		{"compound write", "let x = other(); x += missing(); x.save()", nil},
		{"explicit unknown", "let x: unknown = other(); x.save()", nil},
		{"captured read", "let x = other(); function later() { x.save() }", nil},
		{"captured write", "let x = other(); function update() { x = new Row() } update(); x.save()", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkModelCalls(t, model, api, head+tc.body+" }", tc.want)
		})
	}
}

// +case=Member reads depend on the last writes on each continuing path.
// Spreading a value snapshots its fields at the source read.
// +link=component://docs/compiler/analysis.md#成员值流
func TestTypeScriptMemberValueFlow(t *testing.T) {
	const model = `export class A { save() {} onlyA() {} }
export class B { save() {} }`
	const api = `import { A, B } from '../model/items'
export function a() { return new A() }
export function b() { return new B() }
export function replace(box, value) { box.row=value }
export function ignore(box, value) {}
export function reversed(value, box) { box.row=value }
export function page(flag:boolean) { return {id:1,...(flag ? {data:{row:a()}} : {})} }
export function make() { return {row:a()} }
export function load(): {row:A} { return {row:a()} }`
	const head = `import {a,b,load,make,replace,reversed,ignore,page} from '../api/list'
export function use(flag:boolean, key:string) { `
	a, b, both := []string{"A.save"}, []string{"B.save"}, []string{"A.save", "B.save"}
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"write", "const x={row:a()}; x.row=b(); x.row.save()", b},
		{"setter", "const x={row:a()}; replace(x,b()); x.row.save()", b},
		{"setter through alias", "const x={row:a()}; const y=x; replace(y,b()); x.row.save()", b},
		{"setter condition", "const x={row:a()}; if(flag)replace(x,b()); x.row.save()", both},
		{"setter rebind during arguments", "let x={row:a()}; replace(x,(x={row:a()})); x.row.save()", a},
		{"ambiguous setter", "const x={row:a()}; let f=ignore; if(flag)f=replace; f(x,b()); x.row.save()", nil},
		{"no effect", "const x={row:a()}; ignore(x,b()); x.row.save()", a},
		{"setter other order", "const x={row:a()}; reversed(b(),x); x.row.save()", b},
		{"setter source", "const x={row:a()}; let v=b(); replace(x,v); v=a(); x.row.save()", b},
		{"setter overwritten", "const x={row:a()}; replace(x,b()); x.row=a(); x.row.save()", a},
		{"setter unknown", "const x={row:a()}; replace(x,missing()); x.row.save()", nil},
		{"closure after setter", "const x={row:a()}; replace(x,b()); const f=()=>x.row.save()", b},
		{"closure before setter", "const x={row:a()}; const f=()=>x.row.save(); replace(x,b())", nil},
		{"closure invokes setter", "const x={row:a()}; const f=()=>replace(x,b()); x.row.save()", nil},
		{"alias inside closure", "const x={row:a()}; const f=()=>{const y=x; y.row=b()}; x.row.save()", nil},
		{"setter copy", "const x={row:a()}; const y={...x}; replace(y,b()); x.row.save()", a},
		{"setter receiver value", "const x={row:a()}; x.row=b(); replace(x,x.row); x.row.save()", b},
		{"alias writes", "const x={row:a()}; const y=x; y.row=b(); x.row.save()", b},
		{"alias reads", "const x={row:a()}; const y=x; x.row=b(); y.row.save()", b},
		{"copy after write", "const x={row:a()}; x.row=b(); const y=x; y.row.save()", b},
		{"chain", "const x={row:a()}; let y=(x); const z=y; z.row=b(); x.row.save()", b},
		{"alias branch", "const x={row:a()}; const y=x; if(flag)y.row=b(); x.row.save()", both},
		{"rebound original", "let x={row:a()}; const y=x; x.row=b(); x={row:a()}; y.row.save()", b},
		{"rebound alias", "const x={row:a()}; let y=x; y={row:a()}; y.row=b(); x.row.save()", a},
		{"old alias", "let x={row:a()}; const y=x; x={row:a()}; y.row=b(); x.row.save()", a},
		{"possible alias", "const x={row:a()}; const y=flag?x:{row:a()}; y.row=b(); x.row.save()", nil},
		{"branch rebind", "const x={row:a()}; let y=x; if(flag)y={row:a()}; y.row=b(); x.row.save()", nil},
		{"alias unknown", "const x={row:a()}; const y=x; y[key]=b(); x.row.save()", nil},
		{"alias delete", "const x={row:a()}; const y=x; delete y.row; x.row.save()", nil},
		{"alias snapshot", "const x={row:a()}; const y=x; y.row=b(); const z={...x}; y.row=a(); z.row.save()", b},
		{"alias closure", "const x={row:a()}; const y=x; const f=()=>x.row.save(); y.row=b()", nil},
		{"alias captured store", "const x={row:a()}; const y=x; const f=()=>{y.row=b()}; x.row.save()", nil},
		{"imported literal", "const x=make(); x.row=b(); x.row.save()", b},
		{"declared contract", "const x=load(); x.row=b(); x.row.save()", a},
		{"literal subscript", "const x={row:a()}; x['row']=b(); x.row.save()", b},
		{"subscript read", "const x={row:a()}; x.row=b(); x['row'].save()", b},
		{"union write", "const x=flag?{row:a()}:{row:b()}; x.row=b(); x.row.save()", b},
		{"spread snapshot join", "const x={row:a()}; x.row=b(); const y={...x}; if(flag)y.row=a(); y.row.save()", both},
		{"spread update", "const x={...load()}; x.row=b(); x.row.save()", b},
		{"added", "const x={}; x.row=b(); x.row.save()", b},
		{"load then store", "const x={row:a()}; const old=x.row; x.row=b(); old.save(); x.row.save()", both},
		{"named source", "const x={row:a()}; let y=b(); x.row=y; y=a(); x.row.save()", b},
		{"other key", "const x={row:a()}; x.other=b(); x.row.save()", a},
		{"join", "const x={row:a()}; if(flag)x.row=b(); x.row.save()", both},
		{"both paths", "const x={}; if(flag)x.row=b(); else x.row=a(); x.row.save()", both},
		{"missing path", "const x={}; if(flag)x.row=b(); x.row.save()", nil},
		{"early exit", "const x={row:a()}; if(flag){x.row=b(); return} x.row.save()", a},
		{"loop", "const x={row:a()}; while(flag){ x.row.save(); x.row=b() }", both},
		{"reset", "let x={row:a()}; x.row=b(); x={row:a()}; x.row.save()", a},
		{"shadow", "const x={row:a()}; { const x={}; x.row=b() } x.row.save()", a},
		{"unknown write", "const x={row:a()}; x.row=missing(); x.row.save()", nil},
		{"conditional unknown", "const x={row:a()}; if(flag)x.row=missing(); x.row.save()", nil},
		{"computed", "const x={row:a()}; x[key]=b(); x.row.save()", nil},
		{"delete", "const x={row:a()}; delete x.row; x.row.save()", nil},
		{"compound", "const x={row:a()}; x.row+=1; x.row.save()", nil},
		{"destructure", "const x={row:a()}; x.row=b(); const {row}=x; row.save()", b},
		{"captured object", "const x={row:a()}; x.row=b(); function later(){x.row.save()}", nil},
		{"nested mutation", "const x={row:a()}; function update(){x.row=b()} update(); x.row.save()", nil},
		{"unreachable", "const x={row:a()}; if(flag){return; x.row=b()} x.row.save()", a},
		{"finally", "const x={row:a()}; try{x.row=a()}finally{x.row=b()} x.row.save()", b},
		{"spread before", "const x={row:a()}; const y={...x}; x.row=b(); y.row.save()", a},
		{"spread after", "const x={row:a()}; x.row=b(); const y={...x}; x.row=a(); y.row.save()", b},
		{"spread override", "const x={row:a()}; x.row=b(); const y={...x,row:a()}; y.row.save()", a},
		{"spread join", "let x=load(); if(flag)x={...x,id:1}; x={...x,id:2}; x.row.save()", a},
		{"spread alternatives", "const x=flag?{row:a()}:{row:b()}; const y={...x}; y.row.save()", both},
		{"optional copy", "const x=flag?{row:a()}:{}; const y={...x}; y.row?.save()", a},
		{"copy pattern", "const {row}={...(flag?{}:{row:a()})}; row?.save()", a},
		{"returned copy", "page(flag).data?.row.save()", a},
		{"asserted copy", "page(flag).data!.row.save()", a},
		{"optional snapshot", "const x=flag?{row:a()}:{}; const y={...x}; x.row=b(); y.row?.save()", a},
		{"earlier field", "const x={row:b(),...(flag?{row:a()}:{})}; x.row.save()", both},
		{"earlier spread", "const x={...make(),...(flag?{row:b()}:{})}; x.row.save()", both},
		{"later field", "const x={...(flag?{row:a()}:{}),row:b()}; x.row.save()", b},
		{"nested fallback", "const x={row:b(),...(flag?{row:a()}:key?{}:{row:a()})}; x.row.save()", both},
		{"nullable alias", "const more=flag?{row:a()}:undefined; const x={row:b(),...more}; x.row.save()", both},
		{"nullable multiple", "const x={row:a(),...(flag?{row:b()}:null),...(key?{row:a()}:null)}; x.row.save()", both},
		{"nullish spread", "const x={row:b(),...(flag?{row:a()}:null)}; x.row.save()", both},
		{"absent spread", "const x={row:b(),...undefined}; x.row.save()", b},
		{"undefined spread", "const x={...(flag?undefined:{row:a()})}; x.row?.save()", a},
		{"unchecked nullable spread", "const x={...(flag?undefined:{row:a()})}; x.row.save()", nil},
		{"multiple optional", "const x={...(flag?{row:a()}:{}),...(key?{row:b()}:{})}; x.row?.save()", both},
		{"copied twice", "const x={...(flag?{row:a()}:{})}; const y={row:b(),...x}; y.row.save()", both},
		{"unknown fallback", "const x={...missing(),...(flag?{row:a()}:{})}; x.row?.save()", nil},
		{"unknown override", "const x={row:b(),...(flag?{row:a()}:missing())}; x.row?.save()", nil},
		{"incomplete keys", "const x={...(flag?{row:a()}:{__proto__:b()})}; x.row?.save()", nil},
		{"not fresh", "const blank={}; const x={...(flag?{row:a()}:blank)}; x.row?.save()", nil},
		{"present null", "const x={row:b(),...(flag?{row:a()}:{row:null})}; x.row?.save()", a},
		{"shadowed undefined", "function useValue(){const undefined=b();const x={...(flag?{row:a()}:{row:undefined})}; x.row.save()}", both},
		{"explicit absence", "const x={row:b(),...(flag?{row:undefined}:{})}; x.row?.save()", b},
		{"override before copy", "const x=flag?{row:a()}:{}; x.row=b(); const y={...x}; y.row.save()", b},
		{"present undefined", "const x={row:b(),...(flag?{row:a()}:{row:undefined})}; x.row?.save()", a},
		{"non-null receiver", "const xs=[{row:a()}]; xs[0]!.row.save()", a},
		{"spread partial", "const x=flag?{row:a()}:{}; const y={...x}; y.row.save()", nil},
		{"spread absent", "const x=flag?{n:1}:{m:2}; const y={row:a(),...x}; y.row.save()", a},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkModelCalls(t, model, api, head+tc.body+" }", tc.want)
		})
	}
}

// +case=Field declarations identify the slot. The last reaching write to
// the object at that slot determines the callable, including through aliases.
// +link=component://docs/compiler/analysis.md#属性中的函数值
func TestInstanceFieldCalls(t *testing.T) {
	const model = `export class A { save() {} }
export class B { save() {} }`
	const head = `import { A, B } from "../model/items"
class Session {
  private item = new A()
  #other = new A()
  run(flag: boolean, unknown: any) {
    const next = new B()
    `
	a, b := []string{"A.save"}, []string{"B.save"}
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"overwrite", "this.item.save = next.save; this.item.save()", b},
		{"private slot", "this.#other.save = next.save; this.#other.save()", b},
		{"independent fields", "this.item.save = next.save; this.#other.save()", a},
		{"alias", "const item = this.item; item.save = next.save; this.item.save()", b},
		{"receiver alias", "const self = this; self.item.save = next.save; this.item.save()", b},
		{"unknown alias type", "const self: any = this; self.item = new B(); this.item.save()", b},
		{"destructure", "this.item.save = next.save; const {item} = this; item.save()", b},
		{"fresh receiver", "this.item.save = next.save; this.item = new A(); this.item.save()", a},
		{"old receiver", "const copy = this.item; this.item.save = next.save; this.item = new A(); copy.save()", b},
		{"arrow after write", "this.item.save = next.save; return () => this.item.save()", b},
		{"arrow before write", "const read = () => this.item.save(); this.item.save = next.save; return read", nil},
		{"arrow mutation", "const set = () => { this.item.save = next.save }; set(); this.item.save()", nil},
		{"unknown write", "this.item.save = unknown; this.item.save()", nil},
		{"conditional", "if (flag) this.item.save = next.save; this.item.save()", []string{"A.save", "B.save"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkModelCalls(t, model, "", head+tc.body+" } }", tc.want)
		})
	}
}

// +case=A closure can reuse the definitions at creation only while its
// captured storage remains stable on all continuations.
// +link=component://docs/compiler/analysis.md#闭包捕获
func TestTypeScriptCaptures(t *testing.T) {
	const model = `export class A { save() {} }
export class B { save() {} }`
	const api = `import { A, B } from '../model/items'
export function a() { return new A() }
export function b() { return new B() }
export async function load(): Promise<{row:A}> { return {row:a()} }`
	const head = `import {a,b,load} from '../api/list'
export async function use(flag:boolean) { `
	a, b := []string{"A.save"}, []string{"B.save"}
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"arrow", "let x=a(); const later=()=>x.save()", a},
		{"function expression", "let x=a(); x=b(); const later=function(){x.save()}", b},
		{"inline callback", "let x=a(); [1].forEach(()=>x.save())", a},
		{"nested", "let x=a(); const later=()=>()=>x.save()", a},
		{"local in nested", "const later=()=>{let x=b(); return ()=>x.save()}", b},
		{"shadow", "let x=a(); const later=()=>{let x=b(); x.save()}; x=b()", b},
		{"join", "let x=a(); if(flag)x=b(); const later=()=>x.save()", []string{"A.save", "B.save"}},
		{"incomplete", "let x; if(flag)x=a(); const later=()=>x.save()", nil},
		{"catch returns", "let x; try{x=await load()}catch{return}; const later=()=>x.row.save()", a},
		{"spread", "let x=await load(); x={...x,flag}; const later=()=>x.row.save()", a},
		{"for binding before creation", "let x=a(); for(const [k,v] of items) log(k,v); const later=()=>x.save()", a},
		{"for binding after creation", "let x=a(); const later=()=>x.save(); for(let {v} of items) log(v)", a},
		{"for assignment", "let x=a(); const later=()=>x.save(); for([x] of items) log(x)", nil},
		{"for default effect", "let x=a(); const later=()=>x.save(); for(const [v=(x=b())] of items) log(v)", nil},
		{"multiple reads", "let x=b(); const later=()=>{ x.save(); x.save() }", []string{"B.save", "B.save"}},
		{"distinct closures", "let x=a(); const before=()=>x.save(); x=b(); const after=()=>x.save()", b},
		{"later write", "let x=a(); const later=()=>x.save(); x=b()", nil},
		{"maybe later", "let x=a(); const later=()=>x.save(); if(flag)x=b()", nil},
		{"different continuation", "let x=a(); if(flag)return ()=>x.save(); x=b()", a},
		{"nested write", "let x=a(); const update=()=>{x=b()}; const later=()=>x.save()", nil},
		{"nested destructuring", "let x=a(); const update=()=>{({x}=next())}; const later=()=>x.save()", nil},
		{"nested loop target", "let x=a(); const update=()=>{for([x] of items) log(x)}; const later=()=>x.save()", nil},
		{"nested member target", "const x={row:a()}; x.row=b(); const update=()=>{[x.row]=items}; const later=()=>x.row.save()", nil},
		{"unrelated targets", "let x=a(); let y; const update=()=>{({x:y}=next())}; const later=()=>x.save()", a},
		{"nested default", "let x=a(); const update=(v=(x=b()))=>v; const later=()=>x.save()", nil},
		{"parenthesized write", "let x=a(); const later=()=>x.save(); (x)=b()", nil},
		{"loop back", "let x=a(); while(flag){ x=b(); enqueue(()=>x.save()) }", nil},
		{"loop break", "let x=a(); while(flag){ x=b(); enqueue(()=>x.save()); break }", b},
		{"assignment RHS", "let x=a(); x=wrap(()=>x.save())", nil},
		{"hoisting", "let x=a(); function later(){x.save()}", nil},
		{"hoisted parent", "let x=a(); function later(){return ()=>x.save()}", nil},
		{"cleanup", "let x=a(); try{return ()=>x.save()}finally{x=b()}", nil},
		{"member", "const x={row:a()}; x.row=b(); const later=()=>x.row.save()", b},
		{"destructured before store", "const x={row:a()}; const {row}=x; x.row=b(); return ()=>row.save()", a},
		{"destructured after store", "const x={row:a()}; x.row=b(); const {row:item}=x; return {later(){item.save()}}", b},
		{"destructured later write", "const x={row:a()}; let {row}=x; const later=()=>row.save(); row=b()", nil},
		{"member later write", "const x={row:a()}; const later=()=>x.row.save(); x.row=b()", nil},
		{"unreachable creation", "let x=a(); return; const later=()=>x.save()", nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.body+" }", tc.want) })
	}
}

// +case=Calling a choice directly preserves every possible return type, just like calling its local copy.
// +link=component://docs/compiler/analysis.md#方法值与调用签名
func TestTypeScriptExpressionCallee(t *testing.T) {
	const model = `export class Row { save() {} onlyA() {} }
export class Other { save() {} }`
	const api = `import { Row, Other } from '../model/items'
export function load(): Row { return new Row() }
export function other(): Other { return new Other() }
export async function fetch(): Promise<Row> { return load() }
export interface Options {
    pick?: (id: number) => Row
    fetch?: () => Promise<Row | undefined>
    unknown?: () => unknown
}`
	const head = `import { load, other, fetch, Options } from '../api/list'
export async function use(options: Options, flag: boolean) { `
	row := []string{"Row.save"}
	both := []string{"Other.save", "Row.save"}
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"local copy", "const pick = options.pick ?? load; pick(1).save()", row},
		{"inline fallback", "(options.pick ?? load)(1).save()", row},
		{"await fallback", "const x = await (options.fetch ?? fetch)(); if (x) x.save()", row},
		{"conditional", "(flag ? load : other)().save()", both},
		{"nested group", "((flag ? load : other))().save()", both},
		{"partial member", "(flag ? load : other)().onlyA()", nil},
		{"unknown return", "(options.unknown ?? load)().save()", nil},
		{"unknown callable", "(missing ?? load)().save()", nil},
		{"overwritten", "let pick = load; pick = other; (pick)().save()", []string{"Other.save"}},
		{"arrow copy", "const pick = options.pick ?? (() => load()); pick(1).save()", row},
		{"arrow fallback", "(options.pick ?? (() => load()))(1).save()", row},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkModelCalls(t, model, api, head+tc.body+" }", tc.want)
		})
	}
}
