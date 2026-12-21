package semantics_test

import (
	"slices"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
)

// +case=Implementation candidates need an actual value for the right slot
// at every observed call, even across module and language boundaries.
// +link=component://docs/analysis.md#跨函数值流
func TestParameterDispatch(t *testing.T) {
	const model = "export function load(){}; export function save(){}"
	const head = "type F=()=>void; interface Job { execute:F }; "
	for _, tc := range []struct {
		name, api, use string
		want           []string
	}{
		{"direct", "function run(fn:F){fn()}", "run(load)", []string{"load"}},
		{"slot", "function run(x:F,fn:F){fn()}", "run(load,save)", []string{"save"}},
		{"separate callers", "function run(fn:F){fn()}", "run(load);run(save)", []string{"load", "save"}},
		{"alias", "function run(fn:F){const f=fn;f()}", "const f=load;run(f)", []string{"load"}},
		{"forward", "function run(fn:F){inner(fn)} function inner(cb:F){cb()}", "run(load)", []string{"load"}},
		{"property", "function run(task:Job){task.execute()}", "run({execute:load})", []string{"load"}},
		{"object alias", "function run(task:Job){task.execute()}", "const task={execute:load};run(task)", []string{"load"}},
		{"copy property", "function run(task:Job){const f=task.execute;f()}", "run({execute:load})", []string{"load"}},
		{"generic", "function run<T extends F>(fn:T){fn()}", "run<typeof load>(load)", []string{"load"}},
		{"branch", "function run(fn:F){fn()}", "run(flag?load:save)", []string{"load", "save"}},
		{"unknown", "function run(fn:F){fn()}", "run(load);run(unknown)", nil},
		{"missing", "function run(fn?:F){fn()}", "run(load);run()", nil},
		{"spread", "function run(fn:F){fn()}", "run(load);run(...args)", nil},
		{"unknown property", "function run(task:Job){task.execute()}", "run({execute:load});run({execute:unknown})", nil},
		{"overwritten", "function run(fn:F){fn=other;fn()}", "run(load)", nil},
		{"mixed", "function run(fn:F){if(flag)fn=unknown;fn()}", "run(load)", nil},
		{"mutated", "function run(task:Job){task.execute=unknown;task.execute()}", "run({execute:load})", nil},
		{"recursive", "function run(fn:F){run(fn);fn()}", "run(load)", nil},
		{"spread override", "function run(task:Job){task.execute()}", "run({execute:load,...unknown})", nil},
		{"caller mutation", "function run(task:Job){task.execute()}", "const job={execute:load};job.execute=unknown;run(job)", nil},
		{"explicit this", "function run(this:void,fn:F){fn()}", "run(load)", []string{"load"}},
		{"separate keys", "function run(task:Job & {skip:F}){task.execute()}", "run({execute:load,skip:save})", []string{"load"}},
		{"no callers", "function run(fn:F){fn()}", "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, level := range []cg.AnalysisLevel{cg.O1, cg.O2} {
				docs := []cg.Document{
					{Path: "impl/tasks.ts", Content: []byte(model)},
					{Path: "api/job.ts", Content: []byte(head + "export " + tc.api)},
					{Path: "app/main.tsx", Content: []byte("import {run} from '../api/job'; import {load,save} from '../impl/tasks'; export function main(flag:boolean){" + tc.use + "}")},
				}
				g, _, err := cg.Build(t.Context(), "argument", docs, cg.Options{Level: level, Admission: cg.AnalysisAdmission()})
				if err != nil {
					t.Fatal(err)
				}
				var got []string
				for _, edge := range g.Relations() {
					if edge.Kind != cg.Calls || edge.Location.Path != "api/job.ts" {
						continue
					}
					to, _ := g.Node(edge.Target)
					if to.Location.Path != "impl/tasks.ts" {
						continue
					}
					if edge.Confidence != cg.Speculative || len(edge.Evidence) != 1 || edge.Evidence[0].Basis != "callable_argument" || edge.Evidence[0].Location == nil || edge.Evidence[0].Location.Path != "app/main.tsx" {
						t.Fatalf("unexpected evidence: %+v", edge)
					}
					got = append(got, to.Name)
					checkDependencyEvidence(t, g, edge.ID)
				}
				slices.Sort(got)
				if !slices.Equal(got, tc.want) {
					t.Errorf("%s: got %v, want %v", level, got, tc.want)
				}
			}
		})
	}
}

// +case=Test doubles must not introduce dependencies from a production
// callback site to tests. Classification follows the build's tag rules.
func TestParameterDispatchTestInputs(t *testing.T) {
	const api = "export function run(fn:()=>void){fn()}"
	for _, tc := range []struct {
		name, path string
		rules      []cg.TagRule
		test       bool
	}{
		{"builtin", "app/entry.spec.ts", nil, true},
		{"custom", "app/entry.ts", []cg.TagRule{{Name: cg.TestTag, Pattern: "^app/"}}, true},
		{"disabled", "app/entry.spec.ts", []cg.TagRule{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, _, err := cg.Build(t.Context(), "inputs", []cg.Document{
				{Path: "api/run.ts", Content: []byte(api)},
				{Path: "prod/main.ts", Content: []byte("import {run} from '../api/run';function load(){};export function main(){run(load)}")},
				{Path: tc.path, Content: []byte("import {run} from '../api/run';function fake(){};export function test(){run(fake)}")},
			}, cg.Options{TagRules: tc.rules})
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, edge := range g.Relations() {
				if edge.Kind != cg.Calls {
					continue
				}
				to, _ := g.Node(edge.Target)
				got = append(got, to.Name)
			}
			want := []string{"load", "run", "run"}
			if !tc.test {
				want = append([]string{"fake"}, want...)
			}
			slices.Sort(got)
			if !slices.Equal(got, want) {
				t.Fatalf("got %v want %v", got, want)
			}
		})
	}
}

// +case=Two different caller expressions can support one target. Keep
// both evidence locations, and anchor the call itself in the callee.
func TestParameterDispatchEvidence(t *testing.T) {
	const body = "export function run(job:{execute:()=>void}){job.execute()}"
	const app = "import {run} from '../api/job'; function load(){}; export function main(){\nrun({execute:load})\nrun({execute:load})\nrun({execute:()=>load()})\n}"
	g, _, err := cg.Build(t.Context(), "locations", []cg.Document{
		{Path: "api/job.ts", Content: []byte(body)},
		{Path: "app/main.ts", Content: []byte(app)},
	}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, edge := range g.Relations() {
		if edge.Kind != cg.Calls || edge.Location.Path != "api/job.ts" {
			continue
		}
		to, _ := g.Node(edge.Target)
		names = append(names, to.Name)
		if to.Name == "load" {
			var lines []int
			for _, proof := range edge.Evidence {
				if proof.Location == nil || proof.Location.Path != "app/main.ts" {
					t.Fatalf("proof: %+v", proof)
				}
				lines = append(lines, proof.Location.Line)
			}
			slices.Sort(lines)
			if !slices.Equal(lines, []int{2, 3}) {
				t.Fatalf("argument lines: %v", lines)
			}
		}
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"execute", "load"}) {
		t.Fatal(names)
	}
}

// +case=Observed callback arguments supply candidate targets for an
// invocation inside a closure, even across a forwarding function.
// +link=component://docs/analysis.md#跨函数值流
func TestGoParameterDispatch(t *testing.T) {
	const api = `package api
type Action func()
func Forward(f Action){Run(f)}
func Run(cb Action){ next:=cb; defer func(){next()}() }`
	const app = `package app
import "example.org/api"
import tasks "example.org/jobs"
func Load(){};func Main(){
 api.Forward(tasks.Load)
 copied:=tasks.Load
 api.Run(copied)
 api.Run(func(){tasks.Save()})
 local:=func(){tasks.Load()}
 api.Run(local)
}`
	for _, level := range []cg.AnalysisLevel{cg.O1, cg.O2} {
		g, r, err := cg.Build(t.Context(), "callbacks", []cg.Document{
			{Path: "api/run.go", Content: []byte(api)},
			{Path: "app/app.go", Content: []byte(app)},
			{Path: "jobs/task.go", Content: []byte("package jobs;func Load(){};func Save(){}")},
			{Path: "app/app_test.go", Content: []byte("package app;import \"example.org/api\";func Fake(){};func TestRun(){api.Run(Fake)}")},
		}, cg.Options{ModulePath: "example.org", Level: level, Admission: cg.AnalysisAdmission()})
		if err != nil || len(r.Diagnostics) != 0 {
			t.Fatal(err, r.Diagnostics)
		}
		want := map[int]int{5: 1, 7: 1, 8: 8, 10: 9}
		edges := 0
		for _, edge := range g.Relations() {
			if edge.Kind != cg.Calls || edge.Location.Path != "api/run.go" || api[edge.Location.StartByte:edge.Location.EndByte] != "next()" {
				continue
			}
			edges++
			from, _ := g.Node(edge.Source)
			to, _ := g.Node(edge.Target)
			if from.Name != "func" || edge.Confidence != cg.Speculative || !(to.Name == "Load" && to.Location.Path == "jobs/task.go" || to.Name == "func" && to.Location.Path == "app/app.go") {
				t.Fatalf("%s: %s -> %+v, edge %+v", level, from.Name, to, edge)
			}
			for _, proof := range edge.Evidence {
				at := proof.Location
				if proof.Basis != "callable_argument" || at == nil || at.Path != "app/app.go" || want[at.Line] != to.Location.Line {
					t.Fatalf("proof %+v to %+v", proof, to.Location)
				}
				delete(want, at.Line)
			}
			checkDependencyEvidence(t, g, edge.ID)
		}
		if edges != 3 || len(want) != 0 {
			t.Fatalf("%s: got %d edges, missing argument lines %v", level, edges, want)
		}
	}
}

// +case=Only aligned, stable, complete inputs justify a callback target.
// +link=component://docs/analysis.md#跨函数值流
func TestGoParameterDispatchGuards(t *testing.T) {
	for _, tc := range []struct {
		name, decl, use string
		bound           bool
	}{
		{"literal", "", "func(f func()){f()}(load)", true},
		{"literal copy", "", "run:=func(_,f func()){f()};run(save,load)", true},
		{"literal shadow", "func Run(f func()){defer func(f func()){f()}(load)}", "Run(save)", true},
		{"literal forward", "func Run(f func()){f()}", "func(cb func()){Run(cb)}(load)", true},
		{"variadic literal", "", "func(f func(), _ ...int){f()}(load,1)", false},
		{"method", "func (T) Run(f func()){f()}", "var t T;t.Run(load)", true},
		{"method expression", "func (T) Run(n func(),f func()){f()}", "var t T;T.Run(t,save,load)", false},
		{"variadic", "func Run(f func(), rest ...int){f()}", "Run(load,1)", false},
		{"unknown caller", "func Run(f func()){f()}", "Run(load);Run(cb)", false},
		{"missing actual", "func Run(f func()){f()}", "Run(load);Run()", false},
		{"rewritten actual", "func Run(f func()){f()}", "x:=load;x=cb;Run(x)", false},
		{"escaped actual", "func Run(f func()){f()}", "x:=load;_=&x;Run(x)", false},
		{"rewritten parameter", "func Run(f func()){f=nil;f()}", "Run(load)", false},
		{"escaped parameter", "func Run(f func()){_=&f;f()}", "Run(load)", false},
		{"recursive", "func Run(f func()){Run(f);f()}", "Run(load)", false},
		{"unstable callee", "func Run(f func()){f()}", "x:=Run;var other func(func());if cb!=nil{x=other};x(load)", false},
		{"shadowed name", "func Run(f func()){f()}", "load:=cb;Run(load)", false},
		{"shadowed callback", "func Run(f func()){ {var f func();f()} }", "Run(load)", false},
		{"no caller", "func Run(f func()){f()}", "", false},
		{"generic", "func Run[T any](v T,f func()){f()}", "Run[int](1,load)", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := "package p;type T struct{};func load(){};func save(){};" + tc.decl + "\nfunc Main(cb func()){" + tc.use + "}"
			g, r, err := cg.Build(t.Context(), "inputs", []cg.Document{{Path: "app.go", Content: []byte(src)}}, cg.Options{})
			if err != nil {
				t.Fatal(err)
			}
			at := strings.Index(src, "f()")
			calls, gaps := 0, 0
			for _, edge := range g.Relations() {
				if edge.Kind != cg.Calls || edge.Location.StartByte != at {
					continue
				}
				calls++
				if target, _ := g.Node(edge.Target); target.Name != "load" || edge.Confidence != cg.Speculative {
					t.Fatalf("unexpected target %+v", target)
				}
			}
			for _, d := range r.Diagnostics {
				if d.Code == "dynamic_call" && d.Location.StartByte == at {
					gaps++
				}
			}
			if tc.bound && (calls != 1 || gaps != 0) || !tc.bound && (calls != 0 || gaps != 1) {
				t.Fatalf("calls=%d gaps=%d diagnostics=%+v", calls, gaps, r.Diagnostics)
			}
		})
	}
}
