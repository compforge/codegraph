package semantics_test

import (
	"slices"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=The same body can return different callables to different callers.
// +link=component://docs/compiler/analysis.md#返回值来源
func TestReturnedCallable(t *testing.T) {
	const model = "export function load(){}; export function save(){}"
	const pre = "import {load,save} from '../impl/op'; type F=()=>void; type Job={execute:F}; "
	const caller = "import {make} from '../api/factory'; import {load,save} from '../impl/op'; "
	for _, tc := range []struct {
		name, api, body string
		want            []string
	}{
		{"direct argument token", "function make(fn:F){return save}", "make(load)()", []string{"save"}},
		{"duplicate", "function make(flag:boolean){if(flag)return load;return load}", "const f=make(flag);f()", []string{"load"}},
		{"returned argument", "function make(fn:F){return fn}", "function apply(cb:F){cb()} apply(make(load))", []string{"load"}},
		{"forwarded object", "function make(fn:F){return inner(fn)} function inner(cb:F){return {execute:cb}}", "make(save);make(load).execute()", []string{"load"}},
		{"member written", "function make(fn:F){return {execute:fn}}", "const job=make(load); job.execute=unknown;job.execute()", nil},
		{"caller object written", "function make(job:Job){return job}", "const job={execute:load}; job.execute=unknown; make(job).execute()", nil},
		{"null choice", "function make(flag:boolean){return flag?load:null}", "const f=make(flag);f()", nil},
		{"swallowed", "function make(){try{return load}finally{return}}", "const f=make();f()", nil},
		{"forwarded empty", "function make(flag:boolean){try{if(flag)return; return load}finally{cleanup()}}", "const f=make(flag);f()", nil},
		{"method", "class make { get(fn:F){return fn} }", "const obj=new make(); const f=obj.get(load);f()", []string{"load"}},
		{"arrow", "const make=(fn:F)=>fn", "const a=make(load);make(save);a()", []string{"load"}},
		{"constant", "function make(){return load}", "const f=make();f()", []string{"load"}},
		{"typed", "function make():F{return load}", "const f=make();f()", []string{"load"}},
		{"direct", "function make(fn:F){return fn}", "make(load)()", []string{"load"}},
		{"slot", "function make(x:F,y:F){return y}", "const f=make(load,save);f()", []string{"save"}},
		{"separate", "function make(fn:F):F{return fn}", "const a=make(load);const b=make(save);a()", []string{"load"}},
		{"unknown sibling", "function make(fn:F){return fn}", "const a=make(load);make(unknown);a()", []string{"load"}},
		{"missing input", "function make(fn:F){return fn}", "make(load);const b=make(unknown);b()", nil},
		{"copy", "function make(fn:F){const copy=fn;return copy}", "const a=make(save);const b=a;b()", []string{"save"}},
		{"wrapper", "function make(fn:F):Job{return {execute:fn}}", "make(load).execute()", []string{"load"}},
		{"field", "function make(job:Job){return job.execute}", "const a=make({execute:save});a()", []string{"save"}},
		{"object", "function make(job:Job){return job}", "const a=make({execute:load});a.execute()", []string{"load"}},
		{"nested", "function make(fn:F){return inner(fn)} function inner(cb:F){return cb}", "const a=make(load);make(save);a()", []string{"load"}},
		{"composed", "function make(fn:F){return fn}", "const a=make(make(load));a()", []string{"load"}},
		{"control flow", "function make(x:boolean){if(x)return load;return save}", "const a=make(flag);a()", []string{"load", "save"}},
		{"conditional", "function make(x:boolean,fn:F){return x?fn:save}", "const a=make(flag,load);a()", []string{"load", "save"}},
		{"finally", "function make(){try{return load}finally{return save}}", "const a=make();a()", []string{"save"}},
		{"unreachable", "function make(){return load;return save}", "const a=make();a()", []string{"load"}},
		{"fallthrough", "function make(x:boolean){if(x)return load}", "const a=make(flag);a()", nil},
		{"empty", "function make(x:boolean){if(x)return;return load}", "const a=make(flag);a()", nil},
		{"nullish", "function make(x:boolean){if(x)return null;return load}", "const a=make(flag);a()", nil},
		{"unknown", "function make(x:boolean){if(x)return load;return unknown}", "const a=make(flag);a()", nil},
		{"overwritten", "function make(fn:F){fn=unknown;return fn}", "const a=make(load);a()", nil},
		{"async", "async function make(){return load}", "const a=make();a()", nil},
		{"cycle", "function make(x:boolean){if(x)return load;return make(true)}", "const a=make(flag);a()", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
				docs := []cg.Document{
					{Path: "impl/op.ts", Content: []byte(model)},
					{Path: "api/factory.ts", Content: []byte(pre + "export " + tc.api)},
					{Path: "app/use.tsx", Content: []byte(caller + "export function run(flag:boolean){" + tc.body + "}")},
				}
				g, _, err := cg.Analyze(t.Context(), "return", docs, cg.Options{Level: level, Admission: cg.AnalysisAdmission()})
				if err != nil {
					t.Fatal(err)
				}
				var got []string
				for _, edge := range g.Relations() {
					if edge.Kind != cg.Calls || edge.Location.Path != "app/use.tsx" {
						continue
					}
					to, _ := g.Node(edge.Target)
					if to.Location.Path != "impl/op.ts" {
						continue
					}
					got = append(got, to.Name)
					checkDependencyEvidence(t, g, edge.ID)
				}
				slices.Sort(got)
				if !slices.Equal(got, tc.want) {
					t.Errorf("%s: got %v want %v", level, got, tc.want)
				}
			}
		})
	}
}

// +case=Creating a closure and invoking it are separate operations.
// A caller may forward a returned value into another function's parameter.
// +link=component://docs/compiler/analysis.md#返回值来源
func TestReturnedClosure(t *testing.T) {
	const factory = "export function make():()=>void { return ()=>work() }; function work(){}"
	const use = "import {make} from '../api/create'; export function run(){const f=make();apply(f);make()} function apply(fn:()=>void){fn()}"
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		g, _, err := cg.Analyze(t.Context(), "closure", []cg.Document{
			{Path: "api/create.ts", Content: []byte(factory)},
			{Path: "app/run.tsx", Content: []byte(use)},
		}, cg.Options{Level: level, Admission: cg.AnalysisAdmission()})
		if err != nil {
			t.Fatal(err)
		}
		var calls []string
		for _, edge := range g.Relations() {
			if edge.Kind != cg.Calls {
				continue
			}
			from, _ := g.Node(edge.Source)
			to, _ := g.Node(edge.Target)
			if to.Name == "=>" {
				checkDependencyEvidence(t, g, edge.ID)
				if len(edge.Evidence) != 1 || edge.Evidence[0].Basis != "callable_result" || edge.Evidence[0].Location == nil || edge.Evidence[0].Location.Path != "app/run.tsx" || edge.Evidence[0].Location.StartByte != strings.Index(use, "make()") {
					t.Fatalf("result evidence: %+v", edge)
				}
			}
			calls = append(calls, from.Name+" -> "+to.Name)
		}
		slices.Sort(calls)
		if !slices.Equal(calls, []string{"=> -> work", "apply -> =>", "run -> apply", "run -> make", "run -> make"}) {
			t.Fatalf("%s calls %v", level, calls)
		}
	}
}
