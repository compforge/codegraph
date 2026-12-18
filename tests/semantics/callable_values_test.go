package semantics_test

import (
	"slices"
	"testing"

	cg "github.com/compforge/codegraph"
)

// +case=Reading a method, invoking a copied value and calling through a
// signature supply independent cross-document evidence.
// +link=component://docs/analysis.md#函数值绑定
func TestCallableValues(t *testing.T) {
	const model = `export class Row { save(){} }
export class Other { save(){} }`
	const api = `import {Row, Other} from "../model/items"
export interface Service<T> {
  load(): T
  refresh(): T
  opaque(): unknown
  convert(x:number): T
  visit(cb:(x:T)=>void): void
  id<U>(x:U): U
}
export type Load<T> = () => T
export interface Options<T> { load: Load<T>; visit: (cb:(x:T)=>void)=>void; plain: T }
export function factory(): Row {return new Row()}
export class Store { get load(): Load<Other> {throw 0} }
export const service: Service<Row> = {} as Service<Row>
export const copied = service.load`
	const head = `import {Service, Options, Store, factory, copied} from "../api/list"
import {Row, Other} from "../model/items"
import * as api from "../api/list"
export function run(s:Service<Row>, second:Service<Other>, flag:boolean, o:Options<Other>, fn:typeof factory, st:Store, xs:number[], other:Other, register:(f:()=>Row)=>void) {
`
	for _, tc := range []struct {
		name, use string
		want      []string
	}{
		{"reference", "register(s.load)", []string{"reads Service.load"}},
		{"discarded", "const load=s.load; load()", []string{"reads Service.load", "calls Service.load"}},
		{"copy", "const a=s.load; const f=(a); f().save()", []string{"reads Service.load", "calls Service.load", "calls Row.save"}},
		{"destructured", "const {load:f}=s; f().save()", []string{"reads Service.load", "calls Service.load", "calls Row.save"}},
		{"reaching copy", "const a=s.load; let f=a; f().save()", []string{"reads Service.load", "calls Service.load", "calls Row.save"}},
		{"field callback", "xs.map(o.load)[0].save()", []string{"reads Options.load", "calls Other.save"}},
		{"direct", "s.load().save()", []string{"calls Service.load", "calls Row.save"}},
		{"exported", "copied().save()", []string{"calls Service.load", "calls Row.save"}},
		{"callback", "xs.map(s.convert)[0].save()", []string{"reads Service.convert", "calls Row.save"}},
		{"context", "const visit=s.visit; visit(x=>x.save())", []string{"reads Service.visit", "calls Service.visit", "calls Row.save"}},
		{"generic", "const id=s.id; id(other).save()", []string{"reads Service.id", "calls Service.id", "calls Other.save"}},
		{"explicit", "const id=s.id; id<Other>(other).save()", []string{"reads Service.id", "calls Service.id", "calls Other.save"}},
		{"field", "o.load().save()", []string{"reads Options.load", "calls Other.save"}},
		{"field copy", "const f=o.load; f().save()", []string{"reads Options.load", "calls Other.save"}},
		{"field context", "o.visit(x=>x.save())", []string{"reads Options.visit", "calls Other.save"}},
		{"getter", "st.load().save()", []string{"reads Store.load", "calls Other.save"}},
		{"query", "fn().save()", []string{"calls Row.save"}},
		{"indexed method", "const f: Service<Row>['load']=fn; f().save()", []string{"calls Row.save"}},
		{"non callable", "o.plain().save()", []string{"reads Options.plain"}},
		{"namespace export", "api.copied().save()", []string{"calls Service.load", "calls Row.save"}},
		{"default value is a signature", "function use(load=s.load) {load().save()}", []string{"reads Service.load", "calls Row.save"}},
		{"generic alternatives", "const id=flag?s.id:second.id; id<Other>(other).save()", []string{"reads Service.id", "reads Service.id", "calls Service.id", "calls Other.save"}},
		{"declaration shared by alternatives", "const id=flag?s.id:second.id; id(other).save()", []string{"reads Service.id", "reads Service.id", "calls Service.id", "calls Other.save"}},
		{"mutable method", "let f=s.load; f().save()", []string{"reads Service.load", "calls Service.load", "calls Row.save"}},
		{"partial write before catch", "let f=s.load; try{f=second.refresh; throw 1}catch{f().save()}", []string{"reads Service.load", "reads Service.refresh", "calls Service.load", "calls Service.refresh", "calls Row.save", "calls Other.save"}},
		{"catch returns", "let f=s.load; try{f=second.refresh}catch{return} f().save()", []string{"reads Service.load", "reads Service.refresh", "calls Service.refresh", "calls Other.save"}},
		{"finally replaces method", "let f=s.load; try{if(flag)return}finally{f=second.refresh} f().save()", []string{"reads Service.load", "reads Service.refresh", "calls Service.refresh", "calls Other.save"}},
		{"methods", "let f=s.load; if(flag) f=second.refresh; f().save()", []string{"reads Service.load", "reads Service.refresh", "calls Service.load", "calls Service.refresh", "calls Row.save", "calls Other.save"}},
		{"same declaration different arguments", "let f; if(flag) f=s.load; else f=second.load; f().save()", []string{"reads Service.load", "reads Service.load", "calls Service.load", "calls Row.save", "calls Other.save"}},
		{"mixed", "let f=factory; if(flag) f=second.refresh; f().save()", []string{"reads Service.refresh", "calls factory", "calls Service.refresh", "calls Row.save", "calls Other.save"}},
		{"conditional", "const f=flag ? s.load : second.refresh; f().save()", []string{"reads Service.load", "reads Service.refresh", "calls Service.load", "calls Service.refresh", "calls Row.save", "calls Other.save"}},
		{"snapshot", "let f=s.load; const copy=f; f=second.refresh; copy().save()", []string{"reads Service.load", "reads Service.refresh", "calls Service.load", "calls Row.save"}},
		{"callback join", "let f=s.convert; if(flag)f=second.convert; xs.map(f)[0].save()", []string{"reads Service.convert", "reads Service.convert", "calls Row.save", "calls Other.save"}},
		{"discarded join", "let f=s.load; if(flag)f=second.refresh; f()", []string{"reads Service.load", "reads Service.refresh", "calls Service.load", "calls Service.refresh"}},
		{"unknown target known signatures", "let f=s.load; if(flag) f=o.load; f().save()", []string{"reads Service.load", "reads Options.load", "calls Row.save", "calls Other.save"}},
		{"unknown result", "let f=s.load; if(flag) f=s.opaque; f().save()", []string{"reads Service.load", "reads Service.opaque", "calls Service.load", "calls Service.opaque"}},
		{"unknown member", "let f=factory; if(flag) f=s.missing; f().save()", nil},
		{"missing path", "let f; if(flag) f=s.load; f().save()", []string{"reads Service.load"}},
		{"incomplete conditional", "const f=flag ? s.load : missing; f().save()", []string{"reads Service.load"}},
		{"overwrite", "let f=s.load; f=unknown; f().save()", []string{"reads Service.load"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			slices.Sort(tc.want)
			for _, level := range []cg.AnalysisLevel{cg.O1, cg.O2} {
				for _, path := range []string{"app/use.ts", "app/use.tsx"} {
					docs := []cg.Document{
						{Path: "model/items.ts", Content: []byte(model)},
						{Path: "api/list.ts", Content: []byte(api)},
						{Path: path, Content: []byte(head + tc.use + "\n}")},
					}
					g, _, err := cg.Build(t.Context(), "values", docs, cg.Options{Level: level, Admission: cg.AnalysisAdmission()})
					if err != nil {
						t.Fatal(err)
					}
					var got []string
					for _, r := range g.Relations() {
						if r.Location.Path != path || r.Kind != cg.Calls && r.Kind != cg.Reads {
							continue
						}
						target, _ := g.Node(r.Target)
						if r.Kind == cg.Reads && target.Kind != cg.Method && target.Kind != cg.Property && target.Kind != cg.Field {
							continue
						}
						got = append(got, string(r.Kind)+" "+target.QualifiedName)
						if target.Location.Path == path || r.Confidence != cg.Constrained {
							t.Fatalf("%s %s unexpected target %s %s", level, path, target.QualifiedName, r.Confidence)
						}
						checkDependencyEvidence(t, g, r.ID)
					}
					slices.Sort(got)
					if !slices.Equal(got, tc.want) {
						t.Fatalf("%s %s got %v, want %v", level, path, got, tc.want)
					}
				}
			}
		})
	}
}
