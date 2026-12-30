package semantics_test

import (
	"slices"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=An unannotated function can supply a cross-file receiver only when
// every value-producing exit is understood. Nested bodies have separate exits.
// +link=component://docs/frontend/README.md
func TestTypeScriptReturnInference(t *testing.T) {
	const model = `export class A {kind: "a"; label: string; run(){} }
export class B {kind: "b"; label: string; other(){} }
export function list(): A[] {return []}
export function load(): Promise<A> {throw 0}`
	const head = `import {A,B,list,load} from "./model";
`
	for _, tc := range []struct {
		name, lib, use string
		want           []string
	}{
		{"direct", "export function make(){return new A()}", "make().run()", []string{"A.run"}},
		{"chain", "function first(){const x=new A();return x} export function make(){return first()}", "make().run()", []string{"A.run"}},
		{"arrow", "export const make=()=>new A()", "make().run()", []string{"A.run"}},
		{"named expression", "export const make=function build(){return new A()}", "make().run()", []string{"A.run"}},
		{"async arrow", "export const make=async ()=>new A()", "(await make()).run()", []string{"A.run"}},
		{"async adoption", "export async function make(flag:boolean){if(flag) return load();return new A()}", "(await make(true)).run()", []string{"A.run"}},
		// +case=An await expression adopts every branch before member lookup.
		{"plain await", "export function make():A {throw 0}", "(await make()).run()", []string{"A.run"}},
		{"mixed await", "export function make():A|Promise<A> {throw 0}", "(await make()).run()", []string{"A.run"}},
		{"distinct await", "export function make():A|Promise<B> {throw 0}", "(await make()).label;(await make()).run()", []string{"A.label", "B.label"}},
		{"unknown await", "export function make():A|Promise<unknown> {throw 0}", "(await make()).run()", nil},
		{"custom then", "interface Deferred extends A {then(done:(b:B)=>void):void} export function make():Deferred {throw 0}", "(await make()).run()", nil},
		{"union thenable", "interface Deferred extends A {then(done:(b:B)=>void):void} export function make():Promise<A>|Deferred {throw 0}", "(await make()).run()", nil},
		{"thenable", "export function make():A & {then(cb:(b:B)=>void):void} {throw 0}", "(await make()).run()", nil},
		{"mixed async expression", "export const make=async (flag:boolean)=>flag?load():new A()", "(await make(true)).run()", []string{"A.run"}},
		{"mutable function", "export let make=()=>new A(); make=()=>mystery()", "make().run()", nil},
		{"promise", "export async function make(){return new A()}", "make().run()", nil},
		{"method", "export class make {get(){return new A()}}", "const obj=new make();obj.get().run()", []string{"A.run"}},
		{"getter", "export class make {get item(){return new A()}}", "const obj=new make();obj.item.run()", []string{"A.run"}},
		{"branches", "export function make(flag:boolean){if(flag)return new A();return new B()}", "make(true).label;make(true).run()", []string{"A.label", "B.label"}},
		{"ternary", "export const make=(flag:boolean)=>flag?new A():new B()", "make(true).label;make(true).run()", []string{"A.label", "B.label"}},
		{"narrowed", "export function make(x:A|B){if(x.kind!=='a')throw 0;return x}", "make(arg).run()", []string{"A.run"}},
		{"array", "export function make(){return list().filter(x=>true)}", "make().map(x=>x.run())", []string{"A.run"}},
		{"nested", "export function make(){function inner(){return new B()}return new A();return new B()}", "make().run()", []string{"A.run"}},
		{"nullable", "export function make(flag:boolean){if(flag)return null;return new A()}", "make(false)?.run()", []string{"A.run"}},
		{"unknown", "export function make(flag:boolean){if(flag)return mystery();return new A()}", "make(true).run()", nil},
		{"explicit", "export function make():Missing{return new A()}", "make().run()", nil},
		{"annotated variable", "export const make:()=>Missing=()=>new A()", "make().run()", nil},
		{"generator", "export function* make(){return new A()}", "make().run()", nil},
		{"handled throw", "export function make(){try{throw 0}catch(e){return new A()}}", "make().run()", []string{"A.run"}},
		{"rethrow", "export function make(){try{return new A()}catch(e){throw e}}", "make().run()", []string{"A.run"}},
		{"finally preserves return", "export function make(){try{return new A()}finally{cleanup()}}", "make().run()", []string{"A.run"}},
		{"finally overrides return", "export function make(){try{return new B()}finally{return new A()}}", "make().run()", []string{"A.run"}},
		{"finally overrides throw", "export function make(){try{throw 1}finally{return new A()}}", "make().run()", []string{"A.run"}},
		{"throw overrides return", "export function make(){try{return new A()}finally{throw 1}}", "make().run()", nil},
		{"conditional override", "export function make(){try{return new A()}finally{if(flag)return new B()}}", "make().label;make().run()", []string{"A.label", "B.label"}},
		{"nested catch", "export function make(){try{try{return new B()}finally{throw 1}}catch{return new A()}}", "make().run()", []string{"A.run"}},
		{"catch falls through", "export function make(){try{return new B()}catch{}return new A()}", "make().run()", nil},
		{"recursive", "export function make(){return other()}function other(){return make()}", "make().run()", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
				for _, ext := range []string{".ts", ".tsx"} {
					path := "use" + ext
					g, _, err := cg.Analyze(t.Context(), "returns", []cg.Document{
						{Path: "model.ts", Content: []byte(model)},
						{Path: "factory" + ext, Content: []byte(head + tc.lib)},
						{Path: path, Content: []byte(`import {make} from "./factory";export async function use(arg:any){` + tc.use + "}")},
					}, cg.Options{Level: level})
					if err != nil {
						t.Fatal(err)
					}
					var got []string
					for _, r := range g.Relations() {
						if r.Location.Path != path || (r.Kind != cg.Reads && r.Kind != cg.Calls) {
							continue
						}
						n, _ := g.Node(r.Target)
						if n.Location.Path != "model.ts" {
							continue
						}
						if r.Confidence != cg.Constrained || (n.Name == "run") != (r.Kind == cg.Calls) {
							t.Fatalf("unexpected evidence %v", r)
						}
						got = append(got, n.QualifiedName)
					}
					slices.Sort(got)
					if !slices.Equal(got, tc.want) {
						t.Fatalf("%s %s got %v want %v", level, ext, got, tc.want)
					}
				}
			}
		})
	}
}
