package semantics_test

import (
	"testing"

	"github.com/compforge/codegraph"
)

// +case=Receiver types must survive a local projection before a cross-file call.
// +link=component://docs/compiler.md#固定点求解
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
		{"returned-closure", "ts", jobClass, imported + "class Worker { job: Job; start(){ return () => this.job.Run() }}", false},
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
			for _, level := range []codegraph.AnalysisLevel{codegraph.O1, codegraph.O2} {
				g, _, err := codegraph.Build(t.Context(), "receivers", docs, codegraph.Options{Level: level})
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
