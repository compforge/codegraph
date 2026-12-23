package main

import (
	"fmt"
	"strings"

	cg "github.com/compforge/codegraph"
)

// Keep a directly imported call in every case, including the partial build.
// Both the location of the application and the supplying operand matter.
func typeScriptCallables() []fixture {
	var out []fixture
	const api = "lib/api.ts"
	const tasks = "impl/tasks.ts"
	const invoke = "export function call(cb:F){cb()}"
	const forward = "export function wrap(fn:F){call(fn)}" + invoke
	const member = "export function call(job:{run:F}){job.run()}"
	const setter = invoke + ";type Box={run:F,other?:F};export function replace(x:Box,next:F){x.run=next}"
	const identity = setter + ";export function identity<T>(x:T):T{const copy=x;return copy}"
	const factory = "export function make(cb:F){return cb}"
	for _, ext := range []string{"ts", "tsx"} {
		use := "app/main." + ext
		arg := func(name, operand string) string {
			return "speculative callable_argument " + api + ":cb() " + tasks + ":" + name + " " + use + ":" + operand
		}
		result := "speculative callable_result " + use + ":make(run)() " + tasks + ":run " + use + ":make(run)"
		property := "speculative callable_argument " + api + ":job.run() " + tasks + ":run " + use + ":{run}"
		add := func(id, body, code string, want ...string) {
			late := ""
			if id == "partial" || id == "supplement" {
				late = "import {late} from '../extra/op';"
			}
			docs := []cg.Document{
				document(api, "type F=()=>void;"+body),
				document(use, "import * as lib from '../lib/api';import {run,save,ok} from '../impl/tasks';"+late+"export function main(flag:boolean){ok();"+code+"}"),
				document(tasks, "export function run(){} export function save(){} export function ok(){}"),
			}
			if id == "supplement" {
				docs = append(docs, document("extra/op.ts", "export function late(){}"))
			}
			if id == "test-input" {
				docs = append(docs, document("test/input.spec.ts", "import {call} from '../lib/api';function fake(){};call(fake)"))
			}
			want = append(want, "exact imported_binding "+use+":ok() "+tasks+":ok")
			out = append(out, fixture{ext + "-callables", id, docs, want, checkTypeScriptCallables})
		}
		add("direct", invoke, "lib.call(run)", arg("run", "run"))
		add("forward", forward, "lib.wrap(run)", arg("run", "run"))
		add("alias", forward, "const op=run;lib.wrap(op)", arg("run", "op"))
		add("join", invoke, "lib.call(run);lib.call(save)", arg("run", "run"), arg("save", "save"))
		add("choice", invoke, "lib.call(flag?run:save)", arg("run", "flag?run:save"), arg("save", "flag?run:save"))
		add("member", member, "lib.call({run})", property)
		add("test-input", invoke, "lib.call(run)", arg("run", "run"))
		add("partial", invoke, "lib.call(run);lib.call(late)")
		add("supplement", invoke, "lib.call(run);lib.call(late)", arg("run", "run"), "speculative callable_argument "+api+":cb() extra/op.ts:late "+use+":late")
		add("result", factory, "const make=lib.make;make(save);make(run)()", result)
		add("unknown", forward, "lib.wrap(run);lib.wrap(missing)")
		add("shadow", "export function call(cb:F){{const cb=missing;cb()}}", "lib.call(run)")
		add("overwrite", "export function call(cb:F){cb=missing;cb()}", "lib.call(run)")
		add("captured-write", "export function call(cb:F){function change(){cb=missing};change();cb()}", "lib.call(run)")
		add("mutated-alias", member, "const obj={run};const copy=obj;copy.run=missing;lib.call(obj)")
		add("setter", setter, "const obj={run};lib.replace(obj,save);lib.call(obj.run)")
		add("forwarded-setter", setter+";export function forward(x:Box,next:F){const copy=x;replace(copy,next)}", "const obj={run};const alias=obj;lib.forward(alias,save);lib.call(obj.run)")
		add("returned-setter", identity, "const obj={run};lib.replace(lib.identity(obj),save);lib.call(obj.run)")
		add("returned-forward", identity+";export function forward(x:Box,next:F){replace(x,next)}", "const obj={run};const copy=lib.identity(obj);lib.forward(copy,save);lib.call(obj.run)")
		add("returned-assignment", identity, "const obj={run};lib.identity(obj).run=save;lib.call(obj.run)")
		add("returned-choice", identity, "const obj={run};const other={run:save};lib.replace(lib.identity(flag?obj:other),save);lib.call(obj.run)")
		add("returned-read", identity, "const obj={run};lib.replace(obj,save);lib.call(lib.identity(obj).run)")
		add("returned-independent", identity, "const obj={run};const other={run:save};lib.replace(lib.identity(other),save);lib.call(lib.identity(obj).run)", "speculative callable_result "+api+":cb() "+tasks+":run "+use+":lib.identity(obj)")
		add("recursive-setter", setter+";export function same(x:Box,flag:boolean):Box{return flag?x:same(x,true)}", "const obj={run};lib.replace(lib.same(obj,flag),save);lib.call(obj.run)")
		add("read-only", setter+";export function inspect(x:Box){return x.run}", "const obj={run};lib.inspect(obj);lib.call(obj.run)", arg("run", "obj.run"))
		add("independent-object", setter, "const obj={run};const other={run};lib.replace(other,save);lib.call(obj.run)", arg("run", "obj.run"))
		add("independent-field", setter, "const obj={run,other:save};lib.replace(obj,save);lib.call(obj.other)", arg("save", "obj.other"))
		add("overridden-key", member, "lib.call({run,...missing})")
		add("cycle", "export function call(cb:F){call(cb);cb()}", "lib.call(run)")
		add("omitted", invoke, "lib.call(run);lib.call()")
		add("extra", invoke, "lib.call(run);lib.call(run,save)")
		add("spread", invoke, "lib.call(run);lib.call(...args)")
		add("fallthrough", "export function make(cb:F){if(flag)return cb}", "lib.make(run)()")
	}
	return out
}

func checkTypeScriptCallables(f fixture, g *cg.Graph) sample {
	text := func(at cg.Location) string {
		for _, doc := range f.docs {
			if doc.Path == at.Path && at.StartByte >= 0 && at.EndByte >= at.StartByte && at.EndByte <= len(doc.Content) {
				return at.Path + ":" + string(doc.Content[at.StartByte:at.EndByte])
			}
		}
		return "invalid location"
	}
	return compareEdges(f, g, func(e cg.Relation) string {
		if e.Kind != cg.Calls {
			return ""
		}
		to, _ := g.Node(e.Target)
		// Direct calls to the fixture's own wrappers and local helpers
		// are outside the callback sites. Always inspect their applications.
		at := text(e.Location)
		if to.Location.Path == f.docs[0].Path && !strings.HasSuffix(at, ":cb()") && !strings.HasSuffix(at, ":job.run()") {
			return ""
		}
		if len(e.Evidence) != 1 || e.Evidence[0].Confidence != e.Confidence {
			return "wrong proof " + at
		}
		proof := e.Evidence[0]
		key := fmt.Sprintf("%s %s %s:%s", proof.Basis, at, to.Location.Path, to.QualifiedName)
		if proof.Location != nil {
			key += " " + text(*proof.Location)
		}
		return key
	})
}
