package main

import (
	"fmt"

	cg "github.com/compforge/codegraph"
)

// Compare application, target and supplying operand. A direct sentinel
// call survives unknown stores and partial builds in every fixture.
func typeScriptMembers() []fixture {
	const api = "lib/api.ts"
	const tasks = "impl/tasks.ts"
	const library = "import {save} from '../impl/tasks';type F=()=>void;type Box={run:F};" +
		"export function call(cb:F){cb()};export function set(x:Box,fn:F=save){x.run=fn};" +
		"export function swap(x:Box,n?:number){x.run=save};export function id(x:Box,n?:number){return x};" +
		"export function make(fn:F){return {group:{run:fn}}};export function constant(fn:F){return save}"
	var out []fixture
	for _, ext := range []string{"ts", "tsx"} {
		app := "app/main." + ext
		arg := func(name, operand string) string {
			return fmt.Sprintf("speculative callable_argument %s:cb() %s:%s %s:%s", api, tasks, name, app, operand)
		}
		local := func(call, name string) string {
			return fmt.Sprintf("constrained callable_binding %s:%s %s:%s %s:%s", app, call, tasks, name, app, name)
		}
		add := func(id, code string, want ...string) {
			extra := ""
			if id == "partial" || id == "supplement" {
				extra = "import {late} from '../extra/op';"
			}
			docs := []cg.Document{
				document(api, library),
				document(app, "import * as lib from '../lib/api';import {run,save,ok} from '../impl/tasks';"+extra+"export function start(flag:boolean,key:string){ok();"+code+"}"),
				document(tasks, "export function run(){} export function save(){} export function ok(){}"),
			}
			if id == "supplement" {
				docs = append(docs, document("extra/op.ts", "export function late(){}"))
			}
			want = append(want, "exact imported_binding "+app+":ok() "+tasks+":ok")
			out = append(out, fixture{ext + "-members", id, docs, want, checkTypeScriptCallables})
		}
		const box = "const box={run};"
		const nested = box + "const pair={box};"
		add("nested", nested+"lib.call(pair.box.run)", arg("run", "pair.box.run"))
		add("nested-store", nested+"pair.box.run=save;lib.call(box.run)", arg("save", "box.run"))
		add("alias", nested+"const copy=pair.box;copy.run=save;lib.call(pair.box.run)", arg("save", "pair.box.run"))
		add("mutable-alias", box+"let copy=box;copy.run=save;lib.call(box.run)", arg("save", "box.run"))
		add("mutable-shorthand", "let {run}= {run:save};lib.call(run)", arg("save", "run"))
		add("shorthand", "const {run}= {run:save};lib.call(run)", arg("save", "run"))
		add("rename", nested+"const {box:{run:fn}}=pair;lib.call(fn)", arg("run", "fn"))
		add("destructured-alias", nested+"const {box:copy}=pair;copy.run=save;box.run()", local("box.run()", "save"))
		add("reassign", box+"let {run:fn}=box;fn=save;lib.call(fn)", arg("save", "fn"))
		add("snapshots", nested+"const old=pair.box.run;box.run=save;const {run:now}=box;old();now()", local("old()", "run"), local("now()", "save"))
		add("rhs-first", box+"box.run=box.run;lib.call(box.run)", arg("run", "box.run"))
		add("short-circuit", box+"flag && (box.run=save);lib.call(box.run)", arg("run", "box.run"), arg("save", "box.run"))
		add("branch", box+"if(flag)box.run=save;lib.call(box.run)", arg("run", "box.run"), arg("save", "box.run"))
		add("both", "const box={run:missing};if(flag)box.run=save;else box.run=run;box.run()", local("box.run()", "run"), local("box.run()", "save"))
		add("restored", box+"box.run=missing;box.run=save;lib.call(box.run)", arg("save", "box.run"))
		add("sibling", "const box={run,other:run};box.run=save;lib.call(box.other)", arg("run", "box.other"))
		add("instance", box+"const other={run};other.run=save;lib.call(box.run)", arg("run", "box.run"))
		add("unknown", box+"if(flag)box.run=missing;lib.call(box.run)")
		add("delete", box+"delete box.run;lib.call(box.run)")
		add("dynamic-receiver", nested+"pair[key].run=save;lib.call(box.run)")
		add("static-key", nested+"pair['box'].run=save;lib.call(box['run'])", arg("save", "box['run']"))
		add("key", nested+"pair.box[key]=save;lib.call(box.run)")
		add("capture", nested+"const change=()=>{pair.box.run=save};lib.call(box.run)")
		add("ambiguous", nested+"const copy=flag?pair.box:missing;copy.run=save;lib.call(box.run)")
		add("default", box+"lib.set(box);lib.call(box.run)")
		add("setter-before-spread", box+"lib.set(box,...args);lib.call(box.run)")
		add("optional", box+"lib.swap(box);lib.call(box.run)")
		add("returned-optional", box+"lib.set(lib.id(box));lib.call(box.run)")
		add("nested-setter", nested+"lib.set(pair.box);lib.call(box.run)")
		add("result", "lib.make(run);lib.make(save).group.run()", "speculative callable_result "+app+":lib.make(save).group.run() "+tasks+":save "+app+":lib.make(save)")
		add("missing-operand", "lib.constant()()")
		add("extra-operand", "lib.constant(run,save)()")
		const incomplete = box + "if(flag)box.run=late;lib.call(box.run)"
		add("partial", incomplete)
		add("supplement", incomplete, arg("run", "box.run"), "speculative callable_argument "+api+":cb() extra/op.ts:late "+app+":box.run")
	}
	return out
}
