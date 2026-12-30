package semantics_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=The checker identifies the declared method at the written key.
// Calls use each read's own value, even when the receiver has several names.
// +link=component://docs/compiler/analysis.md#属性中的函数值
func TestTypeScriptMemberDispatch(t *testing.T) {
	const api = "export class Task { run(){} }; export function save(){}; export function set(x:Task,next=save){x.run=next}"
	const pre = "import {Task,save,set} from '../api/tasks'; export function start(job:Task,flag:boolean,key:string){"
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"method", "const alias=job; alias.run=save; job.run()", []string{"job.run() save"}},
		{"method snapshot", "const {run:old}=job; job.run=save; old(); job.run()", []string{"old() Task.run", "job.run() save"}},
		{"nested method", "const {job:{run:copy}}={job};copy()", []string{"copy() Task.run"}},
		{"partial store", "if(flag) job.run=save;job.run()", []string{"job.run() Task.run", "job.run() save"}},
		{"unknown", "job.run=missing;job.run()", nil},
		{"computed", "job[key]=save;job.run()", nil},
		{"captured", "const setLater=()=>{job.run=save};job.run()", nil},
		{"omitted", "set(job);job.run()", nil},
		{"distinct", "const other=new Task();other.run=save;job.run();other.run()", []string{"job.run() Task.run", "other.run() save"}},
		{"target assignment", "let fn=job.run;fn=save;fn()", []string{"fn() save"}},
		{"captured assignment", "let fn=save;function clear(){fn=missing}fn()", nil},
		{"missing branch", "let fn;if(flag)fn=save;fn()", nil},
		{"static key", "job['run']=save;job.run()", []string{"job.run() save"}},
		{"compound", "job.run ||= save;job.run()", nil},
		{"default pattern", "const {run:f=save}=job;f()", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, ext := range []string{"ts", "tsx"} {
				for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
					src := pre + tc.body + "}"
					path := "app/start." + ext
					docs := []cg.Document{{Path: "api/tasks.ts", Content: []byte(api)}, {Path: path, Content: []byte(src)}}
					g, _, err := cg.Analyze(t.Context(), "members", docs, cg.Options{Level: level, Admission: cg.AnalysisAdmission()})
					if err != nil {
						t.Fatal(err)
					}
					var got []string
					var read bool
					for _, e := range g.Relations() {
						if e.Location.Path != path {
							continue
						}
						n, _ := g.Node(e.Target)
						if e.Kind == cg.Reads && n.QualifiedName == "Task.run" && e.Location.StartByte == strings.Index(src, "run:") {
							read = true
							checkDependencyEvidence(t, g, e.ID)
						}
						if e.Kind != cg.Calls || n.Name == "set" || n.Name == "Task" {
							continue
						}
						if n.Location.Path != "api/tasks.ts" || e.Confidence != cg.Constrained {
							t.Fatalf("unexpected call %+v", e)
						}
						got = append(got, src[e.Location.StartByte:e.Location.EndByte]+" "+n.QualifiedName)
						checkDependencyEvidence(t, g, e.ID)
					}
					slices.Sort(got)
					slices.Sort(tc.want)
					if !slices.Equal(got, tc.want) || strings.Contains(tc.body, "run:") && len(tc.want) > 0 && !read {
						t.Fatalf("%s %s got %v, want %v, read at key=%v", ext, level, got, tc.want, read)
					}
				}
			}
		})
	}
}

// +case=Reusing extracted facts after supplement must re-evaluate an
// incomplete member join. A failed build cannot publish a partial join.
func TestTypeScriptMemberSupplement(t *testing.T) {
	const src = "import {run} from '../lib/tasks';import {save} from '../extra/tasks';export function start(flag:boolean){const job={run};const pair={job};if(flag)pair.job.run=save;const {run:fn}=job;fn()}"
	docs := []cg.Document{{Path: "app/start.tsx", Content: []byte(src)}, {Path: "lib/tasks.ts", Content: []byte("export function run(){}")}, {Path: "extra/tasks.ts", Content: []byte("export function save(){}")}}
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		opts := cg.Options{Level: level, Admission: cg.AnalysisAdmission()}
		b, _, err := buildTestBuilder(t.Context(), "members", docs[:2], opts)
		if err != nil {
			t.Fatal(err)
		}
		before, _, err := b.Analyze(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := addDocumentsSync(b, t.Context(), docs[2]); err != nil {
			t.Fatal(err)
		}
		after, report, err := b.Analyze(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for graph, want := range map[*cg.Graph][]string{before: nil, after: {"run", "save"}} {
			var got []string
			for _, e := range graph.Relations() {
				if e.Kind != cg.Calls {
					continue
				}
				n, _ := graph.Node(e.Target)
				if len(e.Evidence) != 1 || e.Evidence[0].Basis != "callable_binding" || e.Location.StartByte != strings.Index(src, "fn()") {
					t.Fatal(e)
				}
				got = append(got, n.Name)
				checkDependencyEvidence(t, graph, e.ID)
			}
			slices.Sort(got)
			if !slices.Equal(got, want) {
				t.Fatalf("%s got %v, want %v", level, got, want)
			}
		}
		opts.Resources.Analysis.FlowSteps = report.Analysis.FlowSteps - 1
		g, _, err := cg.Analyze(t.Context(), "limit", docs, opts)
		var limit *cg.BuildBudgetError
		if g != nil || !errors.As(err, &limit) || limit.Resource != "FlowSteps" {
			t.Fatalf("%s graph=%v err=%v", level, g, err)
		}
	}
}

// +case=A setter can change later member reads, but cannot redirect a
// function already copied out. A different body or loop has no such order.
// +link=component://docs/compiler/analysis.md#跨函数值流
func TestTypeScriptMemberSetterSnapshot(t *testing.T) {
	const api = "import {save} from '../impl/tasks';type Box={run:()=>void};export function set(box:Box,next=save){box.run=next};export function forward(box:Box){set(box)};export class Task {run(){}}"
	const head = "import * as lib from '../api/set';import {run,save} from '../impl/tasks';export function start(flag:boolean){const box={run,other:save};"
	for _, tc := range []struct {
		name, body string
		snapshot   bool
	}{
		{"before and after", "const before=box.run;lib.set(box);before();const after=box.run;after()", true},
		{"forwarded alias", "const alias=box;const {run:before}=alias;lib.forward(box);before()", true},
		{"conditional", "const before=box.run;if(flag)lib.set(box);before()", true},
		{"multiple", "lib.set(box);const before=box.run;lib.set(box);before()", false},
		{"captured", "const before=box.run;const later=()=>lib.set(box);before()", false},
		{"before loop", "const before=box.run;while(flag){lib.set(box);break}before()", true},
		{"reused parameter", "function again(j:lib.Task){const before=j.run;lib.set(j);before()}const task=new lib.Task();again(task);again(task);lib.set(box)", false},
		{"loop", "while(flag){const before=box.run;lib.set(box);before()}", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, ext := range []string{"ts", "tsx"} {
				for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
					path := "app/start." + ext
					src := head + tc.body + ";box.run();box.other()}"
					docs := []cg.Document{{Path: path, Content: []byte(src)}, {Path: "api/set.ts", Content: []byte(api)}, {Path: "impl/tasks.ts", Content: []byte("export function run(){};export function save(){}")}}
					g, _, err := cg.Analyze(t.Context(), "setter", docs, cg.Options{Level: level, Admission: cg.AnalysisAdmission()})
					if err != nil {
						t.Fatal(err)
					}
					want := map[string]string{"box.other()": "save"}
					if tc.snapshot {
						want["before()"] = "run"
					}
					for _, e := range g.Relations() {
						if e.Kind != cg.Calls || e.Location.Path != path {
							continue
						}
						n, _ := g.Node(e.Target)
						if n.Location.Path == path || n.Location.Path == "api/set.ts" && n.Name != "run" {
							continue
						}
						call := src[e.Location.StartByte:e.Location.EndByte]
						if n.Location.Path != "impl/tasks.ts" || want[call] != n.Name || e.Confidence != cg.Constrained || len(e.Evidence) != 1 || e.Evidence[0].Basis != "callable_binding" || e.Evidence[0].Location == nil {
							t.Fatalf("%s %s %s -> %s %+v", ext, level, call, n.QualifiedName, e.Evidence)
						}
						at := e.Evidence[0].Location
						if at.Path != path || at.StartByte != strings.LastIndex(head, n.Name) || src[at.StartByte:at.EndByte] != n.Name {
							t.Fatalf("wrong supplying operand %+v", at)
						}
						delete(want, call)
						checkDependencyEvidence(t, g, e.ID)
					}
					if len(want) != 0 {
						t.Fatalf("%s %s missing %v", ext, level, want)
					}
				}
			}
		})
	}
}

// +case=Replacing a parent can disconnect a stored function from a fresh
// traversal. An earlier object alias and function copy remain usable.
// +link=component://docs/compiler/analysis.md#属性中的函数值
func TestTypeScriptMemberParentReplacement(t *testing.T) {
	const api = "import {save} from '../impl/tasks';type F=()=>void;export class Task{run(){}};" +
		"export function set(box:{inner:{run:F}}){box.inner={run:save}};export function call(fn:F){fn()};" +
		"type Item={run:F};type Box={inner:Item};export function replace(box:Box,other:Item){box.inner=other};" +
		"export function forward(box:Box,other:Item){replace(box,other)};" +
		"export function swapped(other:Item,box:Box){forward(box,other)};" +
		"export function maybe(box:Box,other:Item,flag:boolean){if(flag)forward(box,other)};" +
		"export function cycle(box:Box,other:Item,flag:boolean){if(flag)cycle(box,other,false);else replace(box,other)}"
	const head = "import * as lib from '../api/set';import {run,save,more} from '../impl/tasks';export function start(key:string){"
	const init = "const box={inner:{run},other:{run}};const distinct={inner:{run}};const alias=box;" +
		"const {inner:old}=alias;old.run=more;const before=box.inner.run;"
	const reads = "before();old.run();distinct.inner.run();box.inner.run();lib.call(box.inner.run);const {inner:{run:after}}=box;after()"

	// +case=A nested write can only kill the definition on the receiver
	// selected at that step. An earlier copy retains its supplying operand.
	const objects = "const original={run};const replacement={run};replacement.run=save;" +
		"const box={inner:original};const before=replacement.run;"
	const observe = "before();original.run();replacement.run();lib.call(replacement.run)"
	const replace = "lib.replace(box,replacement);"
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"literal store", objects + "box[('inner' as keyof typeof box)]=replacement;box.inner.run=more;" + observe,
			[]string{"before() save", "original.run() run", "replacement.run() more", "fn() more"}},
		{"asserted variable", objects + "box[key as 'inner']=replacement;box.inner.run=more;" + observe, []string{"before() save"}},
		{"forwarded", objects + "lib.forward(box,replacement);box.inner.run=more;" + observe, []string{"before() save", "original.run() run"}},
		{"forwarded swapped pairs", objects + "const other={run};const second={inner:original};" +
			"lib.forward(second,other);lib.swapped(replacement,box);box.inner.run=more;other.run();" + observe,
			[]string{"before() save", "original.run() run", "other.run() run"}},
		{"conditional forward", objects + "lib.maybe(box,replacement,!!key);box.inner.run=more;" + observe, []string{"before() save"}},
		{"forward cycle", objects + "lib.cycle(box,replacement,!!key);box.inner.run=more;" + observe, []string{"before() save"}},
		{"detached", objects + replace + "box.inner.run=more;" + observe, []string{"before() save", "original.run() run"}},
		{"dynamic leaf", objects + replace + "const late=box.inner;late[key as 'run']=more;" + observe, []string{"before() save", "original.run() run"}},
		{"prior store", objects + "original.run=save;" + replace + "box.inner.run=more;" + observe, []string{"before() save", "original.run() save"}},
		{"early alias", objects + "const {inner:prior}=box;" + replace + "prior.run=more;" + observe,
			[]string{"before() save", "original.run() more", "replacement.run() save", "fn() save"}},
		{"paired", objects + "const other={run};const second={inner:original};lib.replace(second,other);" + replace + "box.inner.run=more;other.run();" + observe,
			[]string{"before() save", "original.run() run", "other.run() run"}},
		{"conditional", objects + "if(key) lib.replace(box,replacement);box.inner.run=more;" + observe, []string{"before() save"}},
		{"static", init + "alias.inner={run:save};" + reads, []string{"before() more", "old.run() more", "distinct.inner.run() run", "box.inner.run() save", "fn() save", "after() save"}},
		{"computed", init + "box[key]={run:save};" + reads, []string{"before() more", "old.run() more", "distinct.inner.run() run"}},
		{"setter", init + "lib.set(box);box.other.run();" + reads, []string{"before() more", "old.run() more", "distinct.inner.run() run", "box.other.run() run"}},
		{"method", "const box={inner:new lib.Task()};const old=box.inner;box[key]={run:save};box.inner.run();old.run()", []string{"old.run() Task.run"}},
		{"wrapped", init + "lib.set(box);const late=box.inner;const wrapper={late};late.run();wrapper.late.run();old.run()", []string{"old.run() more"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			slices.Sort(tc.want)
			for _, ext := range []string{"ts", "tsx"} {
				for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
					path := "app/start." + ext
					src := head + tc.body + "}"
					docs := []cg.Document{{Path: path, Content: []byte(src)}, {Path: "api/set.ts", Content: []byte(api)}, {Path: "impl/tasks.ts", Content: []byte("export function run(){};export function save(){};export function more(){}")}}
					g, _, err := cg.Analyze(t.Context(), "parent", docs, cg.Options{Level: level, Admission: cg.AnalysisAdmission()})
					if err != nil {
						t.Fatal(err)
					}
					var got []string
					for _, e := range g.Relations() {
						if e.Kind != cg.Calls {
							continue
						}
						n, _ := g.Node(e.Target)
						if n.Location.Path != "impl/tasks.ts" && n.QualifiedName != "Task.run" {
							continue
						}
						code := src
						confidence, basis := cg.Constrained, "callable_binding"
						if e.Location.Path == "api/set.ts" {
							code = api
							confidence, basis = cg.Speculative, "callable_argument"
						}
						if n.QualifiedName == "Task.run" {
							basis = "receiver_binding"
						}
						call := code[e.Location.StartByte:e.Location.EndByte]
						if e.Confidence != confidence || len(e.Evidence) != 1 || e.Evidence[0].Basis != basis {
							t.Fatalf("%s %s %s -> %s %+v", ext, level, call, n.QualifiedName, e)
						}
						got = append(got, call+" "+n.QualifiedName)
						checkDependencyEvidence(t, g, e.ID)
					}
					slices.Sort(got)
					if !slices.Equal(got, tc.want) {
						t.Fatalf("%s %s got %v, want %v", ext, level, got, tc.want)
					}
				}
			}
		})
	}
}

// +case=The method token can refer to an interface even when its
// implementation is dynamic. An unchecked receiver supplies neither.
// +link=component://docs/frontend/typescript.md#被调用成员的声明
func TestGuardedMethodDeclaration(t *testing.T) {
	const model = `export interface Session { close(): void }
export declare function connect(): Promise<Session | undefined>`
	const use = `import { connect } from "./model"
export async function run() {
  let session
  session = await connect()
  if (!session) return
  session.close()
}
export async function unchecked() {
  let other
  other = await connect()
  other.close()
}`
	checkMemberReads(t, model, use, "close", map[string]string{"session.close": "Session.close"}, cg.Constrained)
}
