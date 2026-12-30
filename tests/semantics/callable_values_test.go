package semantics_test

import (
	"slices"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=Reading a method, invoking a copied value and calling through a
// signature supply independent cross-document evidence.
// +link=component://docs/compiler/analysis.md#函数值绑定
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
export class Worker { load():Row {return new Row()} }
export class Derived extends Worker {}
export function next(){return new Other()}
export const service: Service<Row> = {} as Service<Row>
export const copied = service.load`
	const head = `import {Service, Options, Store, Worker, Derived, next, factory, copied} from "../api/list"
import {Row, Other} from "../model/items"
import * as api from "../api/list"
export function run(s:Service<Row>, second:Service<Other>, flag:boolean, o:Options<Other>, fn:typeof factory, st:Store, worker:Worker, child:Derived, xs:number[], other:Other, register:(f:()=>Row)=>void) {
`
	for _, tc := range []struct {
		name, use string
		want      []string
	}{
		{"method assignment", "s.load=next; s.load().save()", []string{"reads Service.load", "writes Service.load", "calls next", "calls Other.save"}},
		{"class assignment", "worker.load=next; worker.load().save()", []string{"reads Worker.load", "writes Worker.load", "calls next", "calls Other.save"}},
		{"inherited assignment", "child.load=next; child.load().save()", []string{"reads Worker.load", "writes Worker.load", "calls next", "calls Other.save"}},
		{"alias assignment", "const copy=s; copy.load=next; s.load().save()", []string{"reads Service.load", "writes Service.load", "calls next", "calls Other.save"}},
		{"saved before assignment", "const old=s.load; s.load=next; old().save()", []string{"reads Service.load", "writes Service.load", "calls Service.load", "calls Row.save"}},
		{"saved after assignment", "s.load=next; const fn=s.load; fn().save()", []string{"reads Service.load", "writes Service.load", "calls next", "calls Other.save"}},
		{"joined method assignment", "if(flag)s.load=next; s.load().save()", []string{"writes Service.load", "calls Service.load", "calls next", "calls Row.save", "calls Other.save"}},
		{"copied method rhs", "s.load=second.refresh; s.load().save()", []string{"reads Service.refresh", "writes Service.load", "reads Service.load", "calls Service.refresh", "calls Other.save"}},
		{"restored assignment", "s.load=unknown; s.load=next; s.load().save()", []string{"writes Service.load", "writes Service.load", "reads Service.load", "calls next", "calls Other.save"}},
		{"unknown key", "const key=missing(); s[key]=next; s.load().save()", []string{"reads Service.load"}},
		{"getter assignment", "st.load=next; st.load().save()", []string{"reads Store.load", "calls Other.save"}},
		{"unknown assignment", "s.load=unknown; s.load().save()", []string{"writes Service.load", "reads Service.load"}},
		{"conditional unknown", "if(flag)s.load=unknown; s.load().save()", []string{"writes Service.load", "reads Service.load"}},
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
			for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
				for _, path := range []string{"app/use.ts", "app/use.tsx"} {
					docs := []cg.Document{
						{Path: "model/items.ts", Content: []byte(model)},
						{Path: "api/list.ts", Content: []byte(api)},
						{Path: path, Content: []byte(head + tc.use + "\n}")},
					}
					g, _, err := cg.Analyze(t.Context(), "values", docs, cg.Options{Level: level, Admission: cg.AnalysisAdmission()})
					if err != nil {
						t.Fatal(err)
					}
					var got []string
					for _, r := range g.Relations() {
						if r.Location.Path != path || r.Kind != cg.Calls && r.Kind != cg.Reads && r.Kind != cg.Writes {
							continue
						}
						target, _ := g.Node(r.Target)
						if r.Kind != cg.Calls && target.Kind != cg.Method && target.Kind != cg.Property && target.Kind != cg.Field {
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

// +case=Only a complete set of value sources can turn a property read into
// calls. A later store cannot change a function already copied out.
// +link=component://docs/compiler/analysis.md#属性中的函数值
func TestMemberCallableFlow(t *testing.T) {
	const model = `export class Row { save(){} }
export class Other { save(){} }
export function load(){ return new Row() }
export function replace(){ return new Other() }
export function make(){return {run:()=>load()}}
export function table(){return {run:load}}
export interface Contract { run: typeof load }
export interface Job {run():Row}
export class Agent {run(){return new Row()}}
export class Access {get run(){return load} set run(fn:typeof load){}}
export class Jobs {
 readonly run:typeof load = () => load()
 readonly named = load
 readonly inline = () => load()
 change = () => load()
 get current(){return load}
}
export class Modified {
 readonly run = () => load()
 constructor(){ this.run = load }
}`
	const head = `import {load,replace,make,table,Jobs,Modified,Contract,Agent,Job,Access} from "../model/items"
export function execute(jobs:Jobs, opt:Contract, flag:boolean, key:string, one:Job|Agent, both:Job & {id:number}, pair:Access){
`
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"union method", "one.run=replace; one.run().save()", []string{"replace", "Other.save"}},
		{"intersection method", "both.run=replace; both.run().save()", []string{"replace", "Other.save"}},
		{"accessor pair", "pair.run=replace; pair.run().save()", []string{"Row.save"}},
		{"instance method", "const a=new Agent(); a.run=replace; a.run().save()", []string{"Agent", "replace", "Other.save"}},
		{"unrelated closure write", "const o={run:load,other:0}; const f=()=>o.run().save(); o.other=1", []string{"load", "Row.save"}},
		{"unrelated nested write", "const o={run:load,meta:{}}; const f=()=>o.run().save(); o.meta.value=1", []string{"load", "Row.save"}},
		{"captured write", "const o={run:load}; const f=()=>{o.run=replace}; o.run()", nil},
		{"conditional result", "const o=flag?{run:load}:{run:replace}; o.run().save()", []string{"load", "replace", "Row.save", "Other.save"}},
		{"incomplete result", "const o=flag?{run:load}:{}; o.run().save()", nil},
		{"missing spread callable", "const o={...(flag?{run:load}:{})}; o.run().save()", nil},
		{"nullable spread callable", "const o={...(flag?{run:load}:null)}; o.run().save()", nil},
		{"spread callable fallback", "const o={run:replace,...(flag?{run:load}:{})}; o.run().save()", []string{"load", "replace", "Row.save", "Other.save"}},
		{"spread changed method", "const a={run(){}}; a.run=replace; const b={...a}; b.run().save()", []string{"replace", "Other.save"}},
		{"recursive member", "const o={run:load}; o.run=o.run; o.run()", []string{"load"}},
		{"unknown method write", "const o={run(){}}; o.run=missing; o.run()", nil},
		{"literal owner", "make().run().save()", []string{"make", "make.run", "Row.save"}},
		{"literal alias", "table().run().save()", []string{"table", "load", "Row.save"}},
		{"shorthand", "const o={load}; o.load()", []string{"load"}},
		{"copied", "const o={run:load}; const f=o.run; f()", []string{"load"}},
		{"destructured", "const o={run:load}; const {run:f}=o; f()", []string{"load"}},
		{"destructured mutable", "let {run:f}={run:load}; f(); f=replace; f()", []string{"load", "replace"}},
		{"destructured unknown", "let {run:f}={run:load}; f=missing; f()", nil},
		{"destructured captured", "let {run:f}={run:load}; function reset(){f=replace} f()", nil},
		{"spread", "const o={run:load}; const p={...o}; p.run()", []string{"load"}},
		{"alias store", "const o={run:load}; const p=o; p.run=replace; o.run().save()", []string{"replace", "Other.save"}},
		{"alias snapshot", "const o={run:load}; const p=o; const f=p.run; o.run=replace; f()", []string{"load"}},
		{"direct store", "const o={run:load}; o.run=replace; o.run().save()", []string{"replace", "Other.save"}},
		{"branch", "const o={run:load}; if(flag)o.run=replace; o.run().save()", []string{"load", "replace", "Row.save", "Other.save"}},
		{"both branches", "const o={run:missing}; if(flag)o.run=replace; else o.run=load; o.run()", []string{"load", "replace"}},
		{"copy before store", "const o={run:load}; const f=o.run; o.run=replace; f()", []string{"load"}},
		{"copy after store", "const o={run:load}; o.run=replace; const f=o.run; f()", []string{"replace"}},
		{"spread snapshot", "const o={run:load}; o.run=replace; const p={...o}; o.run=load; p.run()", []string{"replace"}},
		{"method replaced", "const o={run(){}}; o.run=replace; o.run()", []string{"replace"}},
		{"unknown store", "const o={run:load}; o.run=missing; o.run()", nil},
		{"unknown key", "const o={run:load}; o[key]=replace; o.run()", nil},
		{"unknown branch", "const o={run:load}; if(flag)o.run=opt.run; o.run()", nil},
		{"unknown source", "const o={run:flag?load:missing}; o.run()", nil},
		{"nullable source", "const o={run:flag?load:undefined}; o.run()", nil},
		{"same name distinct source", "const a={run:load}, b={run:replace}; a.run()", []string{"load"}},
		{"independent receiver", "const o={run:load}; o.run=jobs.run; o.run()", []string{"Jobs.run.=>"}},
		{"mixed receivers", "const o=flag?{run:load}:opt; o.run()", nil},
		{"discarded", "const o={run:load}; const f=o.run", nil},
		{"duplicate", "const o={run:load}; if(flag)o.run=load; o.run()", []string{"load"}},
		{"joined literal", "const o=flag?{run:load}:{run:replace}; o.run()", []string{"load", "replace"}},
		{"missing key", "const o=flag?{run:load}:{}; o.run()", nil},
		{"contract only", "opt.run().save()", []string{"Row.save"}},
		{"field", "jobs.run().save()", []string{"Jobs.run.=>", "Row.save"}},
		{"copied field", "const f=jobs.run; f()", []string{"Jobs.run.=>"}},
		{"named field", "jobs.named().save()", []string{"load", "Row.save"}},
		{"inline field", "jobs.inline().save()", []string{"Jobs.inline.=>", "Row.save"}},
		{"mutable field", "jobs.change()", nil},
		{"overwritten field", "new Modified().run()", []string{"Modified.constructor"}},
		{"getter", "jobs.current()", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			slices.Sort(tc.want)
			for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
				for _, path := range []string{"app/use.ts", "app/use.tsx"} {
					g, _, err := cg.Analyze(t.Context(), "dispatch", []cg.Document{
						{Path: "model/items.ts", Content: []byte(model)},
						{Path: path, Content: []byte(head + tc.body + "\n}")},
					}, cg.Options{Level: level, Admission: cg.AnalysisAdmission()})
					if err != nil {
						t.Fatal(err)
					}
					var got []string
					for _, r := range g.Relations() {
						if r.Location.Path != path || r.Kind != cg.Calls {
							continue
						}
						target, _ := g.Node(r.Target)
						got = append(got, target.QualifiedName)
						if target.Location.Path != "model/items.ts" {
							t.Fatalf("unexpected local target %s", target.QualifiedName)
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

// +case=A copied anonymous value retains its own body and the signature
// of the stored expression. Reassignment cannot redirect the earlier copy.
// +link=component://docs/compiler/analysis.md#属性中的函数值
func TestStoredFunctionLiteral(t *testing.T) {
	const src = `import {load,replace} from "../model/items"
export function run(){
 const task={run:load}
 task.run=()=>replace()
 const copy=task.run
 task.run=load
 copy().save()
}`
	const model = `export class Row { save(){} }
export function load(){throw 0}
export function replace(){return new Row()}`
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		g, _, err := cg.Analyze(t.Context(), "literal", []cg.Document{{Path: "model/items.ts", Content: []byte(model)}, {Path: "app/use.ts", Content: []byte(src)}}, cg.Options{Level: level, Admission: cg.AnalysisAdmission()})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, edge := range g.Relations() {
			if edge.Kind != cg.Calls || edge.Location.Path != "app/use.ts" {
				continue
			}
			from, _ := g.Node(edge.Source)
			to, _ := g.Node(edge.Target)
			got = append(got, from.Name+" -> "+to.Name)
		}
		slices.Sort(got)
		if !slices.Equal(got, []string{"=> -> replace", "run -> =>", "run -> save"}) {
			t.Fatalf("%s: %v", level, got)
		}
	}
}

// +case=Direct, deferred, concurrent and copied calls point at the func
// keyword of their own literal. Body calls keep the closure as their owner.
// +link=component://docs/compiler/analysis.md#函数值绑定
func TestGoLiteralCallSites(t *testing.T) {
	const src = `package app
import "example.org/model"
func Run(){
 makeRow:=func() model.Row {return model.Load()}
 alias:=makeRow
 alias().Save()
 { var alias=func(){model.Flush()}; defer alias() }
 go (func(){alias()})()
 func(){func(){model.Flush()}()}()
}`
	docs := []cg.Document{
		{Path: "app/run.go", Content: []byte(src)},
		{Path: "model/row.go", Content: []byte("package model;type Row struct{};func Load() Row{return Row{}};func(Row) Save(){};func Flush(){}")},
	}
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		t.Run(string(level), func(t *testing.T) {
			g, r, err := cg.Analyze(t.Context(), "literals", docs, cg.Options{Level: level, ModulePath: "example.org", Admission: cg.AnalysisAdmission()})
			if err != nil || len(r.Gaps()) > 0 {
				t.Fatal(err, r.Gaps())
			}
			at := func(fragment string) int { return strings.Index(src, fragment) }
			makeRow := at("func() model.Row")
			shadow := at("func(){model.Flush()};")
			concurrent := at("func(){alias()")
			outer := at("func(){func()")
			inner := at("func(){model.Flush()}()")
			want := map[int]int{
				at("alias().Save()"):  makeRow,
				at("alias() }"):       shadow,
				at("(func(){alias()"): concurrent,
				at("alias()}"):        makeRow,
				outer:                 outer,
				inner:                 inner,
			}
			var owners []int
			saved := false
			for _, edge := range g.Relations() {
				if edge.Kind != cg.Calls {
					continue
				}
				from, _ := g.Node(edge.Source)
				to, _ := g.Node(edge.Target)
				if from.Name == "func" {
					owners = append(owners, from.Location.StartByte)
				}
				if to.Name == "Save" && to.Location.Path == "model/row.go" {
					saved = true
				}
				if to.Name != "func" {
					continue
				}
				site := edge.Location.StartByte
				target, ok := want[site]
				if !ok || to.Location.Path != "app/run.go" || to.Location.StartByte != target ||
					edge.Confidence != cg.Constrained || to.NameLocation == nil || to.NameLocation.StartByte != target ||
					src[to.NameLocation.StartByte:to.NameLocation.EndByte] != "func" {
					t.Fatalf("call at %d -> %s:%d (%s, name=%+v), want func at %d (expected site=%t)", site, to.Location.Path, to.Location.StartByte, edge.Confidence, to.NameLocation, target, ok)
				}
				delete(want, site)
			}
			slices.Sort(owners)
			wantOwners := []int{makeRow, shadow, concurrent, outer, inner}
			if len(want) != 0 || !saved || !slices.Equal(owners, wantOwners) {
				t.Fatalf("missing literal calls=%v, owners=%v want %v, save=%t", want, owners, wantOwners, saved)
			}
		})
	}
}

// +case=An initializer does not prove which function runs after a possible
// replacement. An unknown callback retains its own dynamic call site.
func TestGoUnstableLiteralSources(t *testing.T) {
	const src = `package app
var global = func(){}
func Run(cb func(), list []func(), flag bool){
 a:=func(){}
 if flag {a=cb}
 b:=a
 b()
 c:=func(){}
 p:=&c
 *p=cb
 c()
 d:=func(){}
 for _,d=range list{}
 d()
 global()
 cb()
}`
	g, r, err := cg.Analyze(t.Context(), "unknown", []cg.Document{{Path: "app.go", Content: []byte(src)}}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, edge := range g.Relations() {
		if edge.Kind == cg.Calls {
			t.Fatalf("unproven call %+v", edge)
		}
	}
	var gaps []int
	for _, d := range r.Gaps() {
		if d.Code == "dynamic_call" {
			gaps = append(gaps, d.Location.Line)
		}
	}
	slices.Sort(gaps)
	if !slices.Equal(gaps, []int{7, 11, 14, 15, 16}) {
		t.Fatalf("dynamic calls: %v, diagnostics %v", gaps, r.Gaps())
	}
}

// +case=Both a call and a saved method value can take a function variable's
// address implicitly. Its initializer cannot prove the next call target.
// +link=component://docs/frontend/go.md#语言能力与限制
func TestGoLiteralPointerReceiver(t *testing.T) {
	const src = `package app
type F func()
func (f *F) Swap(cb func()){ *f=cb }
func Run(cb func()){
 var direct F=func(){}
 direct.Swap(cb)
 direct()
 var saved F=func(){}
 swap:=(saved).Swap
 swap(cb)
 saved()
}`
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		g, r, err := cg.Analyze(t.Context(), "implicit", []cg.Document{{Path: "app.go", Content: []byte(src)}}, cg.Options{Level: level})
		if err != nil {
			t.Fatal(err)
		}
		for _, edge := range g.Relations() {
			if edge.Kind != cg.Calls {
				continue
			}
			if target, _ := g.Node(edge.Target); target.Name != "Swap" {
				t.Fatalf("%s: unexpected target %s at %d", level, target.Name, edge.Location.StartByte)
			}
		}
		var gaps []int
		for _, d := range r.Gaps() {
			if d.Code == "dynamic_call" {
				gaps = append(gaps, d.Location.StartByte)
			}
		}
		slices.Sort(gaps)
		if !slices.Equal(gaps, []int{strings.Index(src, "direct()"), strings.Index(src, "saved()")}) {
			t.Fatalf("%s: dynamic calls %v, diagnostics %v", level, gaps, r.Gaps())
		}
	}
}
