package semantics_test

import (
	"testing"

	"github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=Receiver types must survive a local projection before a cross-file call.
// +link=component://docs/compiler/README.md#固定点求解
func TestProjectedReceivers(t *testing.T) {
	const jobClass = "export class Job {Run(){}}"
	const holder = jobClass + " export class Holder { job: Job; getJob(): Job { return this.job } }"
	const guarded = "import {Holder} from './lib'; function f(x: unknown) { if (x instanceof Holder) "
	const imported = "import {Job} from './lib'; "
	for _, tc := range []struct {
		name, file, lib, src string
		want                 bool
	}{
		{"guarded-field", "ts", holder, guarded + "{x.job.Run()} }", true},
		{"guarded-result", "tsx", holder, guarded + "{const j=x.getJob(); j.Run()} }", true},
		{"guarded-alias", "ts", holder, guarded + "{const h=x; h.job.Run()} }", true},
		{"guard-invalidated", "ts", holder, guarded + "{x=null; x.job.Run()} }", false},
		{"guard-join", "ts", holder, guarded + "{} x.job.Run() }", false},
		{"range", "go", "package p; type Job interface { Run() }", "package p; func f(jobs ...Job) { for _,job := range jobs { job.Run() } }", true},
		{"anonymous", "go", "package p; type Job struct{}; func (Job) Run() {}", "package p; func f(){ for _,v:=range []struct{ item Job }{{Job{}}} {v.item.Run()} }", true},
		{"return", "go", "package p; type Job struct{}; func (Job) Run() {}; func (j Job) Next() *Job {return &j}", "package p; func f(v struct{ item Job }){ v.item.Next().Run() }", true},
		{"field", "ts", jobClass, imported + "class Worker { private readonly job: Job; start(){ this.job.Run() }}", true},
		{"parameter-property", "ts", jobClass, imported + "class Worker { constructor(private readonly job: Job){} start(){ this.job.Run() }}", true},
		{"parameter-only", "ts", jobClass, imported + "class Worker { constructor(job: Job){} start(){ this.job.Run() }}", false},
		{"private", "ts", jobClass, imported + "class Worker { readonly #job: Job; start(){ this.#job.Run() }}", true},
		{"arrow", "ts", jobClass, imported + "class Worker { job: Job; start(){ const run = () => this.job.Run(); return run }}", true},
		{"returned-closure", "ts", jobClass, imported + "class Worker { job: Job; start(){ return () => this.job.Run() }}", true},
		{"rebound", "ts", jobClass, imported + "class Worker { job: Job; start(){ return function nested(this: unknown){ this.job.Run() } }}", false},
		{"static", "ts", jobClass, imported + "class Worker { job: Job; static start(){ this.job.Run() }}", false},
		{"optional", "ts", jobClass, imported + "function f(flag:boolean){const job=flag ? new Job() : undefined; job?.Run()}", true},
		{"assertion", "ts", jobClass, imported + "function f(flag:boolean){const job=flag ? null : new Job(); job!.Run()}", true},
		{"default", "ts", jobClass, imported + "function f(input?:Job){const job=input ?? new Job(); job.Run()}", true},
		{"mixed", "ts", jobClass, imported + "class Other {} function f(input?:Other){const job=input ?? new Job(); job.Run()}", false},
		{"shadow", "ts", jobClass, imported + "function f(flag:boolean,undefined: unknown){const job=flag ? new Job() : undefined; job?.Run()}", false},
		{"instance", "ts", jobClass, imported + "function f(job: InstanceType<typeof Job>) {job.Run()}", true},
		{"dynamic", "ts", jobClass, "async function f(){const [mod]=await Promise.all([import('./lib')]); const {Job}=mod; let job: InstanceType<typeof Job>; const run=()=>job.Run(); job=new Job(); run()}", true},
		{"type-shadow", "ts", jobClass, imported + "type InstanceType<T> = {other: string}; function f(job: InstanceType<typeof Job>) {job.Run()}", false},
		{"ambiguous", "ts", jobClass, imported + "function f(flag:boolean,other:unknown){const job=flag ? new Job() : other; job?.Run()}", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			docs := []codegraph.Document{{Path: "lib." + tc.file, Content: []byte(tc.lib)}, {Path: "app." + tc.file, Content: []byte(tc.src)}}
			for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
				g, _, err := codegraph.Analyze(t.Context(), "receivers", docs, codegraph.Options{Level: level})
				if err != nil {
					t.Fatal(err)
				}
				count := 0
				for _, r := range g.Relations() {
					if r.Kind != codegraph.Calls || r.Location.Path != docs[1].Path {
						continue
					}
					n, _ := g.Node(r.Target)
					if n.Location.Path == docs[0].Path && n.Name == "Run" {
						if !r.Confidence.AtLeast(codegraph.Constrained) {
							t.Errorf("%s unproven target: %v", level, r)
						}
						count++
					}
				}
				if tc.want && count != 1 || !tc.want && count != 0 {
					t.Errorf("%s calls to Run = %d", level, count)
				}
			}
		})
	}
}

// +case=Receiver evidence follows its function across arrows and stops at a new receiver.
// +link=component://docs/compiler/analysis.md#接收者绑定
func TestTypeScriptReceiverBinding(t *testing.T) {
	const model = `export class Row { save() {} }
export class Other { save() {} }
export interface Box<T> { item:T; run():void }
export interface Owner { item:Row }
export type Handler<T> = (this: Owner, value:T)=>void
export interface Contract { item:Other; run(this:Owner):void }
export interface Fields<T> { item:T; other:Other }
export interface Public<T> extends Omit<Fields<T>, "other"> { run():void }
export interface Only extends Pick<Fields<Row>, "item"> { run():void }
export interface Override extends Omit<Fields<Row>, "item"> { item:Other; run():void }
export interface Cycle extends Omit<Cycle,"key"> { run():void }`
	const api = `import type { Row,Other,Box,Handler } from "../model/items"
export function accept(box:Box<Row>) {}
export function visit(fn:Handler<Other>) {}
export function register<T>(seed:T,box:{item:T;run():void}) {}`
	const head = `import {Row, Other, Owner, Box, Handler, Contract, Public, Only, Override, Cycle} from "../model/items"
import {accept, visit, register} from "../api/list"
export function use(item:Row, other:Other, seed:Owner) {
`
	row, other := []string{"Row.save"}, []string{"Other.save"}
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"literal", `const x={item,run(){this.item.save()}}`, row},
		{"spread", `const x={...seed,run(){this.item.save()}}`, row},
		{"return contract", `function build(input: Omit<Box<Row>,"run">):Box<Row>{return {...input,run(){this.item.save()}}}`, row},
		{"filtered base", `const x:Public<Row>={item,run(){this.item.save()}}`, row},
		{"filtered inherited member", `const x:Public<Row>=missing; x.other.save()`, nil},
		{"selected base", `const x:Only={item,run(){this.item.save()}}`, row},
		{"direct overrides base", `const x:Override={item:other,run(){this.item.save()}}`, other},
		{"outer exclusion", `const x:Omit<Public<Row>,"item">=missing; x.item.save()`, nil},
		{"cyclic base", `const x:Cycle=missing; x.item.save()`, nil},
		{"annotation", `const x:Box<Row>={item,run(){this.item.save()}}`, row},
		{"call contract", `accept({item,run(){this.item.save()}})`, row},
		{"inferred", `register(item,{item,run(){this.item.save()}})`, row},
		{"function property", `const x={item,run:function(){this.item.save()}}`, row},
		{"nested arrow", `const x={item,run(){return ()=>()=>this.item.save()}}`, row},
		{"nested ordinary", `const x={item,run(){return function(){this.item.save()}}}`, nil},
		{"arrow property", `const x={item,run:()=>this.item.save()}`, nil},
		{"shadow", `class C {item!:Other; go(){return {item,run(){this.item.save()}}}}`, row},
		{"lexical arrow", `class C {item!:Other; go(){return {item,run:()=>this.item.save()}}}`, other},
		{"nested object", `const x={item,run(){return {item:other,go(){this.item.save()}}}}`, other},
		{"computed key", `class C {item!:Other; go(){return {item,[this.item.save()](){}}}}`, other},
		{"explicit function", `function f(this:Owner){this.item.save()}`, row},
		{"explicit method", `const x={item:other,run(this:Owner){this.item.save()}}`, row},
		{"explicit class", `class C {item!:Other; run(this:Owner){this.item.save()}}`, row},
		{"direct class shadow", `class C {save(){} run(this:unknown){this.save()}}`, nil},
		{"explicit direct", `function run(this:Row){this.save()}`, row},
		{"contextual generic parameter", `const f:(this:Box<Row>)=>void=function(){this.item.save()}`, row},
		{"explicit unknown", `const x={item,run(this:unknown){this.item.save()}}`, nil},
		{"explicit void", `class C {item!:Row; run(this:void){this.item.save()}}`, nil},
		{"explicit generic", `function f<T extends Owner>(this:T){return ()=>this.item.save()}`, row},
		{"contextual function", `const f:Handler<Other>=function(v){this.item.save(); v.save()}`, []string{"Other.save", "Row.save"}},
		{"contextual callback", `visit(function(v){this.item.save()})`, row},
		{"contextual method", `const x:Contract={item:other,run(){this.item.save()}}`, row},
		{"arrow ignores parameter", `visit(v=>this.item.save())`, nil},
		{"explicit over context", `visit(function(this:Box<Other>,v){this.item.save()})`, other},
		{"contextual void", `const x:{item:Row,run(this:void):void}={item,run(){this.item.save()}}`, nil},
		{"explicit expression", `const x={item:other,run:function(this:Owner){this.item.save()}}`, row},
		{"untyped ordinary", `class C {item!:Row;run(){return function(){this.item.save()}}}`, nil},
		{"parenthesized function", `const x={item,run:(function(){this.item.save()})}`, row},
		{"type alias", `type View<T>={item:T;render:(this:Box<T>)=>void};const x:View<Row>={item,render(){this.item.save()}}`, row},
		{"unknown annotation", `const x:Missing={item,run(){this.item.save()}}`, nil},
		{"unknown spread", `const x={item,...missing,run(){this.item.save()}}`, nil},
		{"static arrow", `class C {item!:Other;static item:Row;static run(){return ()=>this.item.save()}}`, row},
		{"instance field", `class C {item!:Row; run=()=>this.item.save()}`, row},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.body+"\n}", tc.want) })
	}
}
