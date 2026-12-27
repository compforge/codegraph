package semantics_test

import "testing"

// +case=Fixed positions carry distinct methods only while every consumed
// value supports the invocation. An ordinary index has no such evidence.
// +link=component://docs/compiler/analysis.md#迭代与位置投影
func TestTupleMethodSources(t *testing.T) {
	const model = `export class A { readonly tag="a"; save(n:number) {} }
 export class B { readonly tag="b"; save(n:number) {} }
 export class C { save(n:string) {} }
 export class Child extends A {}`
	const use = `import {A,B,C,Child} from "../model/items"
 export async function run(a:A,b:B,c:C,child:Child,flag:boolean,unknown:unknown,rows:A[],pair:readonly [A,B],union:A|B){
 `
	both := []string{"A.save", "B.save"}
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"required slots", `for(const x of pair)x.save(1)`, both},
		{"inherited", `for(const x of [a,child] as const)x.save(1)`, []string{"A.save"}},
		{"narrowed", `for(const x of pair)if(x.tag==="b")x.save(1)`, []string{"B.save"}},
		{"static union", `union.save(1)`, nil},
		{"union slot", `for(const x of [a,union] as const)x.save(1)`, nil},
		{"unknown input", `for(const x of [a,unknown] as const)x.save(1)`, nil},
		{"incompatible", `for(const x of [a,c] as const)x.save(1)`, nil},
		{"settled", `const xs=await Promise.allSettled([a,b]);for(const x of xs)if(x.status!=="rejected")x.value.save(1)`, both},
		{"unguarded", `const xs=await Promise.allSettled([a,b]);for(const x of xs)x.value.save(1)`, nil},
		{"changed slot", `const xs=await Promise.all([a,b]);xs[0]=missing;for(const x of xs)x.save(1)`, nil},
		{"flat map", `rows.flatMap(()=>[a,b] as const).map(x=>x.save(1))`, both},
		{"shadowed", `const Promise={all(input:unknown):[A,B]{throw 0}};const xs=await Promise.all([a,b]);for(const x of xs)x.save(1)`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, "", use+tc.body+"\n}", tc.want) })
	}
}

// +case=Both remaining alternatives inherit one method. The third slot
// remains an independent target only at the unguarded call.
// +link=component://docs/compiler/analysis.md#迭代与位置投影
func TestTupleNarrowedMethod(t *testing.T) {
	const model = `export class Root { save() {} }
export class A extends Root { readonly tag="a" }
export class B extends Root { readonly tag="b" }
export class C { readonly tag="c"; save() {} }`
	const use = `import {A,B,C} from "../model/items"
export function run(tuple: readonly [A,B,C]) { for(const v of tuple) `
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"tag", `if(v.tag!=="c") v.save()`, []string{"Root.save"}},
		{"instance", `if(!(v instanceof C)) v.save()`, []string{"Root.save"}},
		{"all", `v.save()`, []string{"C.save", "Root.save"}},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, "", use+tc.body+"}", tc.want) })
	}
}

// +case=The SDK can keep either of two structurally compatible promises
// after reduction. Ordinary immediate values retain their original proof.
// +link=component://docs/frontend/typescript.md#局部值的来源
func TestTupleCacheRead(t *testing.T) {
	const model = `export class Row{save(){}}
export class Key{save(){}}`
	const api = `import {Row,Key} from "../model/items"
export function loadRow():Promise<Row>{throw 0}
export function loadKey():Promise<Key>{throw 0}`
	const imports = `import {Row,Key} from "../model/items"
import {loadRow,loadKey} from "../api/list"
`
	t.Run("plain", func(t *testing.T) {
		checkModelCalls(t, model, api, imports+`async function run(old:Row|undefined){
 const [plain]=await Promise.all([old??=new Row()]);plain.save()
 }`, []string{"Row.save"})
	})
	t.Run("compatible promises", func(t *testing.T) {
		checkModelCalls(t, model, api, imports+`class Cache{
 #pending?:Promise<Row>
 async run(){const [,v]=await Promise.all([loadRow(), this.#pending??=loadKey()]);v?.save()}
 }`, []string{"Key.save", "Row.save"})
	})
}
