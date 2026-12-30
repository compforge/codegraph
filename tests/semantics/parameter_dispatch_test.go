package semantics_test

import (
	"slices"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=Implementation candidates need an actual value for the right slot
// at every observed call, even across module and language boundaries.
// +link=component://docs/compiler/analysis.md#跨函数值流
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
		{"setter", "function run(fn:F){fn()}", "const task={execute:load};function replace(x:{execute:()=>void}){x.execute=save};replace(task);run(task.execute)", nil},
		{"forwarded setter", "function run(task:Job){task.execute()}", "const task={execute:load};function replace(x:{execute:()=>void}){x.execute=save};function forward(x:{execute:()=>void}){const alias=x;replace(alias)};forward(task);run(task)", nil},
		{"returned setter", "function run(fn:F){fn()}", "const obj={run:load};function identity<T>(x:T){const alias=x;return alias};function set(x:typeof obj){x.run=save};set(identity(obj));run(obj.run)", nil},
		{"returned read", "function run(fn:F){fn()}", "const obj={run:load};function identity<T>(x:T){return x};function set(x:typeof obj){x.run=save};set(obj);run(identity(obj).run)", nil},
		{"returned other", "function run(fn:F){fn()}", "const obj={run:load};const other={run:load};function identity<T>(x:T){return x};function set(x:typeof obj){x.run=save};set(identity(other));run(obj.run)", []string{"load"}},
		{"explicit this", "function run(this:void,fn:F){fn()}", "run(load)", []string{"load"}},
		{"separate keys", "function run(task:Job & {skip:F}){task.execute()}", "run({execute:load,skip:save})", []string{"load"}},
		{"no callers", "function run(fn:F){fn()}", "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
				docs := []cg.Document{
					{Path: "impl/tasks.ts", Content: []byte(model)},
					{Path: "api/job.ts", Content: []byte(head + "export " + tc.api)},
					{Path: "app/main.tsx", Content: []byte("import {run} from '../api/job'; import {load,save} from '../impl/tasks'; export function main(flag:boolean){" + tc.use + "}")},
				}
				g, _, err := cg.Analyze(t.Context(), "argument", docs, cg.Options{Level: level, Admission: cg.AnalysisAdmission()})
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
			g, _, err := cg.Analyze(t.Context(), "inputs", []cg.Document{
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
	g, _, err := cg.Analyze(t.Context(), "locations", []cg.Document{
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
// +link=component://docs/compiler/analysis.md#跨函数值流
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
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		g, r, err := cg.Analyze(t.Context(), "callbacks", []cg.Document{
			{Path: "api/run.go", Content: []byte(api)},
			{Path: "app/app.go", Content: []byte(app)},
			{Path: "jobs/task.go", Content: []byte("package jobs;func Load(){};func Save(){}")},
			{Path: "app/app_test.go", Content: []byte("package app;import \"example.org/api\";func Fake(){};func TestRun(){api.Run(Fake)}")},
		}, cg.Options{ModulePath: "example.org", Level: level, Admission: cg.AnalysisAdmission()})
		if err != nil || len(r.Gaps()) != 0 {
			t.Fatal(err, r.Gaps())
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
// +link=component://docs/compiler/analysis.md#跨函数值流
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
		{"too few arguments", "func Run(f func()){f()}", "Run(load);Run()", true},
		{"too many arguments", "func Run(f func()){f()}", "Run(load);Run(save,save)", true},
		{"incompatible callback", "func Run(f func()){f()}", "Run(load);Run(1)", true},
		{"incompatible sibling", "func Run(f func(), n int){f()}", `Run(load,0);Run(save,"bad")`, true},
		{"tuple argument", "func Run(f func(),n int){f()};func pair()(func(),int){return save,0}", "Run(load,0);Run(pair())", false},
		{"unknown tuple", "func Run(f func(),n int){f()}", "Run(load,0);Run(missing())", false},
		{"spread", "func Run(f func()){f()}", "Run(load);Run([]func(){save}...)", false},
		{"rewritten actual", "func Run(f func()){f()}", "x:=load;x=cb;Run(x)", false},
		{"escaped actual", "func Run(f func()){f()}", "x:=load;_=&x;Run(x)", false},
		{"rewritten parameter", "func Run(f func()){f=nil;f()}", "Run(load)", false},
		{"escaped parameter", "func Run(f func()){_=&f;f()}", "Run(load)", false},
		{"recursive", "func Run(f func()){Run(f);f()}", "Run(load)", false},
		{"unstable callee", "func Run(f func()){f()}", "x:=Run;var other func(func());if cb!=nil{x=other};x(load)", false},
		{"known empty field", "type Job struct{Run func()};func Run(f func()){if f!=nil{f()}}", "Run(Job{Run:load}.Run);Run(Job{}.Run)", true},
		{"empty forwarded copy", "type Job struct{Run func()};func Run(f func()){if f!=nil{f()}};func Send(g func()){Run(g)}", "j:=Job{};x:=j.Run;Send(x);Run(load)", true},
		{"only empty fields", "type Job struct{Run func()};func Run(f func()){if f!=nil{f()}}", "j:=Job{};Run(j.Run);Run(Job{}.Run)", false},
		{"unknown field", "type Job struct{Run func()};func Run(f func()){f()}", "Run(Job{Run:cb}.Run);Run(load)", false},
		{"mutated field argument", "type Job struct{Run func()};func Run(f func()){f()}", "j:=Job{Run:load};j.Run=cb;Run(j.Run)", false},
		{"method argument", "func (T) Work(){};func Run(f func()){f()}", "var t T;Run(t.Work)", false},
		{"shadowed name", "func Run(f func()){f()}", "load:=cb;Run(load)", false},
		{"shadowed callback", "func Run(f func()){ {var f func();f()} }", "Run(load)", false},
		{"no caller", "func Run(f func()){f()}", "", false},
		{"generic", "func Run[T any](v T,f func()){f()}", "Run[int](1,load)", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := "package p;type T struct{};func load(){};func save(){};" + tc.decl + "\nfunc Main(cb func()){" + tc.use + "}"
			g, r, err := cg.Analyze(t.Context(), "inputs", []cg.Document{{Path: "app.go", Content: []byte(src)}}, cg.Options{})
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
			for _, d := range r.Gaps() {
				if d.Code == "dynamic_call" && d.Location.StartByte == at {
					gaps++
				}
			}
			if tc.bound && (calls != 1 || gaps != 0) || !tc.bound && (calls != 0 || gaps != 1) {
				t.Fatalf("calls=%d gaps=%d diagnostics=%+v", calls, gaps, r.Gaps())
			}
		})
	}
}

// +case=The selected field remains a read. A closure calls only values
// passed through the matching slot, including through a forwarding copy.
// +link=component://docs/compiler/analysis.md#跨函数值流
func TestGoFieldDispatch(t *testing.T) {
	const api = `package api
type Hook func()
type Config struct{Run Hook; Other func()}
func Forward(cfg Config){copy:=cfg;Use(copy)}
func Use(cfg Config){defer func(){if cfg.Run!=nil{cfg.Run()}}()}`
	const app = `package app
import "example.org/api"
import "example.org/jobs"
func Wrap(cb func()){api.Use(api.Config{Run:cb})}
func Main(){
 cfg:=api.Config{Run:jobs.Load,Other:jobs.Ignore}
 api.Forward(cfg)
 api.Forward(api.Config{Other:jobs.Ignore})
 api.Use(api.Config{Run:func(){jobs.Ignore()}})
 Wrap(jobs.Save)
}`
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		g, r, err := cg.Analyze(t.Context(), "field", []cg.Document{
			{Path: "api/run.go", Content: []byte(api)},
			{Path: "app/main.go", Content: []byte(app)},
			{Path: "jobs/jobs.go", Content: []byte("package jobs;func Load(){};func Save(){};func Ignore(){}")},
			{Path: "app/main_test.go", Content: []byte("package app;import \"example.org/api\";func Fake(){};func TestUse(){api.Use(api.Config{Run:Fake})}")},
		}, cg.Options{ModulePath: "example.org", Level: level, Admission: cg.AnalysisAdmission()})
		if err != nil || len(r.Gaps()) != 0 {
			t.Fatal(err, r.Gaps())
		}
		want := map[string]string{"Load": "cfg", "func": "api.Config{Run:func(){jobs.Ignore()}}", "Save": "jobs.Save"}
		read := false
		at := strings.Index(api, "cfg.Run()")
		for _, edge := range g.Relations() {
			if edge.Location.Path != "api/run.go" {
				continue
			}
			target, _ := g.Node(edge.Target)
			if edge.Kind == cg.Reads && edge.Location.StartByte == at+len("cfg.") && target.QualifiedName == "Config.Run" {
				read = true
			}
			if edge.Kind != cg.Calls || edge.Location.StartByte != at {
				continue
			}
			from, _ := g.Node(edge.Source)
			if from.Name != "func" || edge.Confidence != cg.Speculative || len(edge.Evidence) != 1 {
				t.Fatalf("caller %+v, edge %+v", from, edge)
			}
			proof := edge.Evidence[0]
			loc := proof.Location
			if loc == nil || loc.Path != "app/main.go" || proof.Basis != "callable_argument" || app[loc.StartByte:loc.EndByte] != want[target.Name] {
				t.Fatalf("%s -> %s proof %+v at %+v", level, target.Name, proof, loc)
			}
			if target.Name == "func" && target.Location.StartByte != strings.Index(app, "func(){jobs.Ignore()}") {
				t.Fatalf("wrong literal: %+v", target.Location)
			}
			delete(want, target.Name)
			checkDependencyEvidence(t, g, edge.ID)
		}
		if len(want) != 0 || !read {
			t.Fatalf("%s: missing=%v read=%t", level, want, read)
		}
	}
}

// +case=Instances of one struct type keep distinct field values and body owners.
func TestGoLocalFieldDispatch(t *testing.T) {
	const src = `package p
type Item struct{Run func()}
func A(){};func B(){}
func Main(){
 a:=Item{Run:A}
 b:=Item{Run:B}
 copy:=a
 copy.Run()
 run:=b.Run
 run()
 Item{Run:func(){B()}}.Run()
}`
	g, r, err := cg.Analyze(t.Context(), "local", []cg.Document{{Path: "app.go", Content: []byte(src)}}, cg.Options{})
	if err != nil || len(r.Gaps()) != 0 {
		t.Fatal(err, r.Gaps())
	}
	want := map[int]string{strings.Index(src, "copy.Run()"): "A", strings.Index(src, "run()"): "B", strings.Index(src, "Item{Run:func()"): "func"}
	for _, edge := range g.Relations() {
		if edge.Kind != cg.Calls {
			continue
		}
		from, _ := g.Node(edge.Source)
		if from.Name != "Main" {
			continue
		}
		target, _ := g.Node(edge.Target)
		if target.Name != want[edge.Location.StartByte] || edge.Confidence != cg.Constrained || edge.Evidence[0].Basis != "callable_binding" {
			t.Fatalf("unexpected call to %s at %+v", target.Name, edge)
		}
		delete(want, edge.Location.StartByte)
	}
	if len(want) != 0 {
		t.Fatalf("missing calls %v", want)
	}
}

// +case=An initialized embedded field is a valid key. Its own callback
// cannot displace the directly declared field passed to another function.
// +link=component://docs/frontend/go.md#语言能力与限制
func TestGoFieldAsArgument(t *testing.T) {
	const src = `package p
type Hook func()
type Base struct{Run Hook}
type Outer struct{Base; Run Hook}
func Load(){}
func Save(){}
func Use(f Hook){f()}
func Main(){
 j:=Outer{Base:Base{Run:Save},Run:Load}
 j.Run()
 Use(j.Run)
 copy:=j.Run
 Use(copy)
}`
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		g, r, err := cg.Analyze(t.Context(), "field-argument", []cg.Document{{Path: "p.go", Content: []byte(src)}}, cg.Options{Level: level})
		if err != nil || len(r.Gaps()) != 0 {
			t.Fatal(err, r.Gaps())
		}
		want := map[string]cg.Confidence{"j.Run()": cg.Constrained, "f()": cg.Speculative}
		for _, edge := range g.Relations() {
			if edge.Kind != cg.Calls {
				continue
			}
			site := src[edge.Location.StartByte:edge.Location.EndByte]
			if site != "j.Run()" && site != "f()" {
				continue
			}
			target, _ := g.Node(edge.Target)
			if target.Name != "Load" || edge.Confidence != want[site] {
				t.Fatalf("%s %s -> %s %v", level, site, target.Name, edge.Confidence)
			}
			delete(want, site)
			if site == "f()" {
				var args []string
				for _, proof := range edge.Evidence {
					if proof.Location == nil || proof.Basis != "callable_argument" {
						t.Fatal(proof)
					}
					args = append(args, src[proof.Location.StartByte:proof.Location.EndByte])
				}
				slices.Sort(args)
				if !slices.Equal(args, []string{"copy", "j.Run"}) {
					t.Fatal(args)
				}
			}
		}
		if len(want) != 0 {
			t.Fatalf("missing %v", want)
		}
	}
}

// +case=Unknown sources block the complete join. A proven omitted key
// alone cannot establish an implementation.
// +link=component://docs/frontend/go.md#语言能力与限制
func TestGoFieldDispatchGuards(t *testing.T) {
	const prefix = `package p
type Hook func()
type Job struct{Run Hook}
func (j *Job) Reset(){j.Run=nil}
func (h *Hook) Reset(){*h=nil}
func Load(){}
`
	for _, tc := range []struct{ name, decl, body string }{
		{"unknown value", "func Use(j Job){j.Run()}", "Use(Job{Run:Load});Use(Job{Run:cb})"},
		{"unknown object", "func Use(j Job){j.Run()}", "Use(Job{Run:Load});Use(input)"},
		{"all omitted", "func Use(j Job){j.Run()}", "Use(Job{})"},
		{"positional", "func Use(j Job){j.Run()}", "Use(Job{Run:Load});Use(Job{cb})"},
		{"mutated parameter", "func Use(j Job){j.Run=nil;j.Run()}", "Use(Job{Run:Load})"},
		{"closure write", "func Use(j Job){defer func(){j.Run=nil}();j.Run()}", "Use(Job{Run:Load})"},
		{"pointer parameter", "func Use(j *Job){j.Run()}", "Use(&Job{Run:Load})"},
		{"field address", "func Use(j Job){p:=&j.Run;*p=nil;j.Run()}", "Use(Job{Run:Load})"},
		{"method alias", "func Use(j Job){reset:=j.Reset;reset();j.Run()}", "Use(Job{Run:Load})"},
		{"field method", "func Use(j Job){j.Run.Reset();j.Run()}", "Use(Job{Run:Load})"},
		{"cycle", "func Use(j Job){Use(j);j.Run()}", "Use(Job{Run:Load})"},
		{"caller write", "func Use(j Job){j.Run()}", "j:=Job{Run:Load};j.Run=cb;Use(j)"},
		{"caller escape", "func Use(j Job){j.Run()}", "j:=Job{Run:Load};_= &j;Use(j)"},
		{"promoted", "type Outer struct{Job};func Use(j Outer){j.Run()}", "Use(Outer{Job:Job{Run:Load}})"},
		{"unknown key", "func Use(j Job){j.Run()}", "Use(Job{Run:Load});Use(Job{Unknown:Load})"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := prefix + tc.decl + "\nfunc Main(input Job,cb Hook){" + tc.body + "}"
			g, r, err := cg.Analyze(t.Context(), "guard", []cg.Document{{Path: "app.go", Content: []byte(src)}}, cg.Options{})
			if err != nil {
				t.Fatal(err)
			}
			at := strings.Index(src, "j.Run()")
			for _, edge := range g.Relations() {
				if edge.Kind == cg.Calls && edge.Location.StartByte == at {
					t.Fatalf("unproven target %+v", edge)
				}
			}
			for _, d := range r.Gaps() {
				if d.Location.StartByte == at && d.Code == "dynamic_call" {
					return
				}
			}
			t.Fatalf("expected dynamic call, got %+v", r.Gaps())
		})
	}
}

// +case=A local call and a forwarded argument can share the same keyed
// initializer. Each call retains its own evidence even when the read is cached.
// +link=component://docs/compiler/analysis.md#跨函数值流
func TestGoCallbackEvidenceThroughAlias(t *testing.T) {
	const api = "package p; type Job struct{ Run func() }; func Use(j Job){j.Run()}"
	const app = "package p; func Load(){}; func Main(){f:=Load; x:=Job{Run:f}; Use(x); x.Run()}"
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		g, r, err := cg.Analyze(t.Context(), "alias", []cg.Document{
			{Path: "api.go", Content: []byte(api)},
			{Path: "main.go", Content: []byte(app)},
		}, cg.Options{Level: level})
		if err != nil || len(r.Gaps()) != 0 {
			t.Fatal(level, err, r.Gaps())
		}
		want := map[string]struct {
			basis      string
			at         int
			confidence cg.Confidence
		}{
			"api.go":  {"callable_argument", strings.Index(app, "Use(x)") + len("Use("), cg.Speculative},
			"main.go": {"callable_binding", strings.Index(app, "Run:f") + len("Run:"), cg.Constrained},
		}
		for _, edge := range g.Relations() {
			if edge.Kind != cg.Calls {
				continue
			}
			target, _ := g.Node(edge.Target)
			if target.Name != "Load" {
				continue
			}
			w, ok := want[edge.Location.Path]
			if !ok || edge.Confidence != w.confidence || len(edge.Evidence) != 1 {
				t.Fatalf("%v unexpected call %+v", level, edge)
			}
			e := edge.Evidence[0]
			if e.Basis != w.basis || e.Location == nil || e.Location.Path != "main.go" || e.Location.StartByte != w.at || e.Location.EndByte != w.at+1 {
				t.Fatalf("%v %s evidence %+v at %+v", level, edge.Location.Path, e, e.Location)
			}
			delete(want, edge.Location.Path)
		}
		if len(want) != 0 {
			t.Fatalf("%v missing calls %v", level, want)
		}
	}
}

// +case=An unresolved caller blocks the whole callback join. Rebinding
// cached TS/TSX inputs must restore both original argument locations.
// +link=component://docs/compiler/analysis.md#跨函数值流
func TestTypeScriptCallableSupplement(t *testing.T) {
	const api = "type F=()=>void;export function wrap(fn:F){call(fn)}function call(cb:F){const copy=cb;copy()}"
	const app = "import {wrap} from '../lib/api';import {run} from '../impl/task';import {late} from '../extra/more';export function main(){wrap(run);wrap(late)}"
	docs := []cg.Document{
		{Path: "lib/api.ts", Content: []byte(api)},
		{Path: "app/main.tsx", Content: []byte(app)},
		{Path: "impl/task.ts", Content: []byte("export function run(){}")},
	}
	more := cg.Document{Path: "extra/more.ts", Content: []byte("export function late(){}")}
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		opts := cg.Options{Level: level, Admission: cg.AnalysisAdmission()}
		builder, report, err := buildTestBuilder(t.Context(), "flow", docs, opts)
		if err != nil {
			t.Fatal(err)
		}
		gap := false
		for _, diag := range report.Gaps() {
			if diag.Code == "unresolved_call" && diag.Location.Path == "lib/api.ts" && diag.Location.StartByte == strings.Index(api, "copy()") {
				gap = true
			}
		}
		if !gap {
			t.Fatal("missing unresolved callback", report.Gaps())
		}
		check := func(g *cg.Graph, complete bool) {
			t.Helper()
			var got []string
			for _, edge := range g.Relations() {
				if edge.Kind != cg.Calls || edge.Location.Path != "lib/api.ts" || edge.Location.StartByte != strings.Index(api, "copy()") {
					continue
				}
				from, _ := g.Node(edge.Source)
				to, _ := g.Node(edge.Target)
				if from.Name != "call" || edge.Confidence != cg.Speculative || len(edge.Evidence) != 1 || edge.Evidence[0].Basis != "callable_argument" {
					t.Fatal(edge)
				}
				at := edge.Evidence[0].Location
				if at == nil || at.Path != "app/main.tsx" || at.StartByte != strings.LastIndex(app, to.Name) || at.EndByte != at.StartByte+len(to.Name) {
					t.Fatal(to, at)
				}
				checkDependencyEvidence(t, g, edge.ID)
				got = append(got, to.Location.Path+":"+to.Name)
			}
			slices.Sort(got)
			if !complete && len(got) != 0 || complete && !slices.Equal(got, []string{"extra/more.ts:late", "impl/task.ts:run"}) {
				t.Fatalf("%s complete=%v targets %v", level, complete, got)
			}
		}
		check(builder.Result(), false)
		if _, err := addDocumentsSync(builder, t.Context(), more); err != nil {
			t.Fatal(err)
		}
		check(builder.Result(), true)
		fresh, _, err := cg.Analyze(t.Context(), "flow", append(docs, more), opts)
		if err != nil {
			t.Fatal(err)
		}
		check(fresh, true)
	}
}

// +case=Main supplies Work to Forward. Run owns the callback invocation,
// while both dependency projections retain the original injection proof.
// +link=component://docs/compiler/analysis.md#跨函数值流
func TestForwardedCallbackEvidence(t *testing.T) {
	for _, tc := range []struct{ ext, api, app, other string }{
		{"go", `package api
func Forward(f func()){Run(f)}
func Run(cb func()){cb()}`, `package app
import "example.org/api"
func Work(){}
func Main(){api.Forward(Work)}`, `func Other(f func()){api.Forward(f)}`},
		{"ts", `export function Forward(f:()=>void){Run(f)}
function Run(cb:()=>void){cb()}`, `import {Forward} from '../api/run'
function Work(){}
export function Main(){Forward(Work)}`, `export function Other(f:()=>void){Forward(f)}`},
		{"js", `export function Forward(f){Run(f)}
function Run(cb){cb()}`, `import {Forward} from '../api/run'
function Work(){}
export function Main(){Forward(Work)}`, `export function Other(f){Forward(f)}`},
	} {
		t.Run(tc.ext, func(t *testing.T) {
			api, app := "api/run."+tc.ext, "app/main."+tc.ext
			for _, level := range []analysis.Level{analysis.O0, analysis.O1, analysis.O2} {
				for _, unknown := range []bool{false, true} {
					main := tc.app
					if unknown {
						main += "\n" + tc.other
					}
					g, _, err := cg.Analyze(t.Context(), "forward", []cg.Document{
						{Path: api, Content: []byte(tc.api)}, {Path: app, Content: []byte(main)},
					}, cg.Options{ModulePath: "example.org", Level: level, Admission: cg.AnalysisAdmission()})
					if err != nil {
						t.Fatal(err)
					}
					found := 0
					for _, edge := range g.Relations() {
						if edge.Kind != cg.Calls || edge.Location.Path != api || tc.api[edge.Location.StartByte:edge.Location.EndByte] != "cb()" {
							continue
						}
						found++
						from, _ := g.Node(edge.Source)
						to, _ := g.Node(edge.Target)
						if from.Name != "Run" || to.Name != "Work" || to.Location.Path != app || edge.Confidence != cg.Speculative || len(edge.Evidence) != 1 {
							t.Fatalf("%s: %s -> %s %+v", level, from.Name, to.Name, edge)
						}
						proof := edge.Evidence[0]
						at := proof.Location
						if proof.Basis != "callable_argument" || at == nil || at.Path != app || at.StartByte != strings.LastIndex(main, "Work") || main[at.StartByte:at.EndByte] != "Work" {
							t.Fatalf("%s: %+v at %+v", level, proof, at)
						}
						checkDependencyEvidence(t, g, edge.ID)
					}
					want := 0
					if !unknown && level != analysis.O0 {
						want = 1
					}
					if found != want {
						t.Fatalf("%s unknown=%v: got %d calls, want %d", level, unknown, found, want)
					}
				}
			}
		})
	}
}
