package semantics_test

import (
	"slices"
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
