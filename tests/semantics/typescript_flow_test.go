package semantics_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=Only the guarded lexical binding can supply an instance method.
// +link=component://docs/compiler/README.md
func TestTypeScriptFlow(t *testing.T) {
	for _, ext := range []string{"ts", "tsx"} {
		for _, tc := range []struct {
			name, body string
			want       []int
		}{
			{"branch", "if (x instanceof Event) { x.send() } else { x.send() } x.send()", []int{0}},
			{"negative", "if (!(x instanceof Event)) return; x.send()", []int{0}},
			{"throw", "if (!(x instanceof Event)) throw 0; x.send()", []int{0}},
			{"ternary", "return x instanceof Event ? x.send() : x.send()", []int{0}},
			{"and", "return x instanceof Event && x.send()", []int{0}},
			{"or", "return !(x instanceof Event) || x.send()", []int{0}},
			{"qualified", "if (x instanceof events.Message) x.send()", []int{0}},
			{"write", "if (x instanceof Event) { x.send(); x = y; x.send() }", []int{0}},
			{"join", "if (x instanceof Event) { if(flag) x = y; x.send() }", nil},
			{"nested scope", "if (x instanceof Event) { { let x: unknown; x.send() } x.send() }", []int{1}},
			{"independent body", "if (x instanceof Event) { function later() { x.send() } x.send() }", []int{1}},
			{"type only", "if (x instanceof OnlyType) x.send()", nil},
			{"shadow class", "{ let Event: any; if(x instanceof Event) x.send() }", nil},
			{"guard on every iteration", "while (x instanceof Event) { x.send(); x = y } x.send()", []int{0}},
			{"loop invariant", "if(x instanceof Event) { for (const item of items) x.send(); x.send() }", []int{0, 1}},
			{"loop carried write", "if(x instanceof Event) { while(flag) { x.send(); x = y } }", nil},
			{"loop carried guard", "do { x.send() } while (x instanceof Event)", nil},
			{"exit guard", "while (!(x instanceof Event)) { x = y } x.send()", []int{0}},
			{"break bypasses guard", "while (!(x instanceof Event)) { break } x.send()", nil},
			{"loop target", "if(x instanceof Event) { for (x of items) x.send(); x.send() }", nil},
			{"catch guard", "try { throw x } catch(e){ if(x instanceof Event) x.send() } x.send()", []int{0}},
			{"catch shadow", "if(x instanceof Event){try { x.send() } catch(x){ x.send() } x.send()}", []int{0, 2}},
			{"catch mutation", "if(x instanceof Event){ try { x=y; throw 0 } catch { x.send() } }", nil},
			{"catch terminates", "try {if(!(x instanceof Event)) throw 0} catch {return} x.send()", []int{0}},
			{"finally joins but does not resume return", "if(x instanceof Event){try {if(flag){x=y;return}}finally{x.send()} x.send()}", []int{1}},
			{"finally guard", "try { if(flag)return } finally { if(x instanceof Event) x.send() } x.send()", []int{0}},
			{"finally mutation", "if(x instanceof Event){try { x.send() }finally{x=y} x.send()}", []int{0}},
			{"continue through finally", "if(x instanceof Event){while(flag){x.send(); try {continue} finally{x=y}}}", nil},
			{"switch break through finally", "if(x instanceof Event){switch(flag){case true:try{break}finally{x=y}} x.send()}", nil},
			{"break through finally", "while (!(x instanceof Event)) { try { break } finally {} } x.send()", nil},
			{"loop write", "if(x instanceof Event) {while(flag){x = y} x.send()}", nil},
			{"both arms", "if(flag) { if(!(x instanceof Event)) return } else if (!(x instanceof Event)) return; x.send()", []int{0}},
		} {
			t.Run(ext+"/"+tc.name, func(t *testing.T) {
				const head = "import { Message as Event } from './model'; import * as events from './model'; import type { Message as OnlyType } from './model'; export function use(x: unknown,y:unknown,flag:boolean) { "
				src := head + tc.body + " }"
				path := "app." + ext
				g, _, err := cg.Analyze(t.Context(), "flow", []cg.Document{
					{Path: path, Content: []byte(src)},
					{Path: "model.ts", Content: []byte("export class Message { send() {} }")},
				}, cg.Options{})
				if err != nil {
					t.Fatal(err)
				}
				var got []int
				for _, edge := range g.Relations() {
					if edge.Kind != cg.Calls || edge.Location.Path != path {
						continue
					}
					target, _ := g.Node(edge.Target)
					if target.QualifiedName != "Message.send" || edge.Confidence != cg.Constrained {
						t.Fatalf("unexpected call %+v", edge)
					}
					got = append(got, strings.Count(src[:edge.Location.StartByte], "x.send()"))
				}
				slices.Sort(got)
				if !slices.Equal(got, tc.want) {
					t.Fatalf("calls %v, want %v", got, tc.want)
				}
			})
		}
	}
}

// +case=A write inside a block reaches the join unless it shadows the outer variable or exits early.
func TestTypeScriptReachingCalls(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"closure after assignment", "let f = a; f=b; const later=()=>f()", []string{"0:b"}},
		{"closure before assignment", "let f = a; const later=()=>f(); f=b", nil},
		{"sequential", "let f = a; f(); f = b; f()", []string{"0:a", "1:b"}},
		{"branch", "let f = a; if(flag) { f = b; f() } f()", []string{"0:b", "1:a", "1:b"}},
		{"both arms", "let f; if(flag) f = a; else f = b; f()", []string{"0:a", "0:b"}},
		{"exit", "let f = a; if(flag) {f = b; return f()} f()", []string{"0:b", "1:a"}},
		{"shadow", "let f = a; { let f = b; f() } f()", []string{"0:b", "1:a"}},
		{"unknown path", "let f = a; if(flag) f = unknown; f()", nil},
		{"uninitialized", "let f; if(flag) f = a; f()", nil},
		{"zero or more", "let f = a; while(flag) { f = b } f()", []string{"0:a", "0:b"}},
		{"back edge", "let f = a; while(flag) { f(); f = b }", []string{"0:a", "0:b"}},
		{"never entered", "let f = a; while(false) { f = b } f()", []string{"0:a"}},
		{"exactly once", "let f = a; do { f(); f = b } while(false); f()", []string{"0:a", "1:b"}},
		{"do while", "let f = a; do { f = b } while(flag); f()", []string{"0:b"}},
		{"do continue", "let f = a; do { f = b; continue } while(flag); f()", []string{"0:b"}},
		{"for update", "let f; for (f = a; flag; f = b) { f(); continue } f()", []string{"0:a", "0:b", "1:a", "1:b"}},
		{"break skips update", "let f = a; for (;; f = a) { f = b; break } f()", []string{"0:b"}},
		{"for of", "let f = a; for (const x of items) { f = b } f()", []string{"0:a", "0:b"}},
		{"for in", "let f = a; for (const x in items) { f = b } f()", []string{"0:a", "0:b"}},
		{"switch break", "let f = a; switch(flag){case true: f=b; break; default: return} f()", []string{"0:b"}},
		{"switch duplicate label", "let f=a; switch(flag){case true: break; case true:f=b; break} f()", []string{"0:a"}},
		{"switch update on continue", "let f=a; for(;flag;f=b){f(); switch(flag){case true:continue;default:break} break}", []string{"0:a", "0:b"}},
		{"switch bypass", "let f = a; switch(flag){case true: f=b; break} f()", []string{"0:a", "0:b"}},
		{"switch fallthrough", "let f = a; switch(flag){case true: f=b; default: f()}", []string{"0:a", "0:b"}},
		{"switch in loop", "let f = a; for(;;f=a){switch(flag){case true: f=b; break; default: continue} f(); break}", []string{"0:b"}},
		{"loop in switch", "let f = a; switch(flag){case true: while(true){f=b;break} f();break;default:return}", []string{"0:b"}},
		{"computed case order", "let f=a; switch(flag){case true: break; case (f=b): f(); break; default:f()}", []string{"0:b", "1:b"}},
		{"nested break", "let f = a; while(true) { while (flag) { break } f = b; break } f()", []string{"0:b"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const head = "import {a,b} from './model'; export function use(flag:boolean) { "
			src := head + tc.body + " }"
			g, _, err := cg.Analyze(t.Context(), "reach", []cg.Document{
				{Path: "app.tsx", Content: []byte(src)},
				{Path: "model.ts", Content: []byte("export function a() {} export function b() {}")},
			}, cg.Options{})
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, edge := range g.Relations() {
				if edge.Kind != cg.Calls {
					continue
				}
				target, _ := g.Node(edge.Target)
				if edge.Confidence != cg.Constrained || target.Location.Path != "model.ts" {
					t.Fatalf("unexpected target %+v", edge)
				}
				got = append(got, fmt.Sprintf("%d:%s", strings.Count(src[:edge.Location.StartByte], "f()"), target.Name))
			}
			slices.Sort(got)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("calls %v, want %v", got, tc.want)
			}
		})
	}
}

func TestTSXGuardInJSX(t *testing.T) {
	const src = "import {Message} from './model'; export function View(x:unknown) { return <div>{x instanceof Message ? x.render() : null}</div> }"
	g, _, err := cg.Analyze(t.Context(), "jsx", []cg.Document{
		{Path: "app.tsx", Content: []byte(src)},
		{Path: "model.ts", Content: []byte("export class Message { render() {} }")},
	}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	rows := query(t, g, "MATCH (:Function {name:'View'})-[:calls]->(m:Method) RETURN m.name AS name", nil)
	if len(rows) != 1 || rows[0]["name"] != "render" {
		t.Fatalf("JSX calls %v", rows)
	}
}

// +case=Runtime checks refine only the tested storage. A deferred use
// also needs a stable binding between creation and execution.
// +link=component://docs/compiler/analysis.md#运行时类型检查
func TestTypeScriptRuntimeGuards(t *testing.T) {
	const model = `export class Row {save(){}}
export class Other {save(){}}`
	const api = `import {Row} from "../model/items"
export function load(): number | {rows:Row[]} {throw 0}`
	const head = `import {Row,Other} from "../model/items"
import {load} from "../api/list"
export function run(x:Row|number, y:Row|string|boolean, box:{item:Row|number}, other:Other, flag:boolean) {
`
	row := []string{"Row.save"}
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"literal fallback", `const k:string|true=missing; const db:Record<string,Row>=missing; const id=k===true?"default":k; db[id].save()`, row},
		{"literal reversed", `const r:Row|"absent"=missing; if("absent"!==r)r.save()`, row},
		{"literal early exit", `const r:Row|0=missing; if(r===0)return; r.save()`, row},
		{"literal match", `const k:string|true=missing; const db:Record<string,Row>=missing; if(k==="a")db[k].save()`, row},
		{"literal impossible", `const r:Row|0=missing; if(r===1)r.save()`, nil},
		{"literal loose", `const r:Row|0=missing; if(r!=0)r.save()`, nil},
		{"literal open", `const r:Row|boolean=missing; if(r!==true)r.save()`, nil},
		{"literal rebound", `let r:Row|false=missing; if(r!==false){r=false;r.save()}`, nil},
		{"alias typeof", `const numeric=typeof x==="number"; if(numeric)return; x.save()`, row},
		{"alias array", `const z:Row|Other[]=missing; const many=Array.isArray(z); if(!many)z.save()`, row},
		{"early exit", `if(typeof x==="number")return; x.save()`, row},
		{"reversed", `if("number" != (typeof (x))) x.save()`, row},
		{"object", `if(typeof x==="object") x.save()`, row},
		{"contradiction", `if(typeof x==="object" && typeof x==="number") x.save()`, nil},
		{"incompatible class", `if(typeof other==="string") other.save()`, nil},
		{"function", `const z:Row|(()=>void)=missing; if(typeof z!=="function") z.save()`, row},
		{"opaque function", `const z:unknown=missing; if(typeof z==="function") z.save()`, nil},
		{"conditional cleanup", `try {if(typeof x==="number")return} finally {x.save()}`, nil},
		{"captured and local", `if(typeof y==="boolean")return;return ()=>{if(typeof y!=="string") y.save()}`, row},
		{"loop back edge", `while(flag){if(typeof x==="number")return;const f=()=>x.save();x=1}`, nil},
		{"wrong branch", `if(typeof x==="number") x.save()`, nil},
		{"unknown comparison", `if(typeof x!==kind) x.save()`, nil},
		{"unknown kind", `if(typeof x!=="numeric") x.save()`, nil},
		{"conjunction", `if(typeof y!=="string" && typeof y!=="boolean") y.save()`, row},
		{"join", `if(typeof y==="string" || typeof y==="boolean") return; y.save()`, row},
		{"partial join", `if(flag && typeof x==="number")return; x.save()`, nil},
		{"switch", `switch(typeof y){case "boolean":case "string":return;default:y.save()}`, row},
		{"nested path", `if(typeof box.item!=="number")box.item.save()`, row},
		{"member write", `if(typeof box.item!=="number"){box.item=1; box.item.save()}`, nil},
		{"reassignment", `if(typeof x!=="number"){x=1; x.save()}`, nil},
		{"array", `const z:Row[]|number=missing; if(typeof z==="object") z[0].save()`, row},
		{"array guard", `const z:Row|Other[]=missing; if(!Array.isArray(z)) z.save()`, row},
		{"captured result", `const data=load(); if(typeof data==="number")return; return [1].map(()=>data.rows.map(r=>r.save()))`, row},
		{"captured parameter", `if(typeof x==="number")return; return ()=>x.save()`, row},
		{"later store", `if(typeof x==="number")return; const f=()=>x.save(); x=1; return f`, nil},
		{"inner store", `if(typeof x==="number")return; return ()=>{x=1;x.save()}`, nil},
		{"sibling writer", `if(typeof x==="number")return; return [()=>x.save(),()=>{x=1}]`, nil},
		{"hoisted", `if(typeof x==="number")return; function f(){x.save()}; return f`, nil},
		{"captured tag", `const data:{kind:"ok",row:Row}|{kind:"error"}=missing; if(data.kind!=="ok")return; return ()=>data.row.save()`, row},
		{"captured alias write", `const data:{kind:"ok",row:Row}|{kind:"error"}=missing;const alias=data;if(data.kind!=="ok")return;const f=()=>data.row.save();alias.kind="error";return f`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.body+"\n}", tc.want) })
	}
}

// +case=The receiver of a field read is narrowed only on the continuing path.
func TestTypeScriptNarrowedRead(t *testing.T) {
	const src = "export class Problem { code = 0 } export function code(x:unknown) { if (!(x instanceof Problem)) return; return x.code }"
	g, _, err := cg.Analyze(t.Context(), "field", []cg.Document{{Path: "app.ts", Content: []byte(src)}}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range g.Relations() {
		if r.Kind != cg.Reads || r.Location.StartByte != strings.LastIndex(src, "code") {
			continue
		}
		target, _ := g.Node(r.Target)
		if target.QualifiedName == "Problem.code" && r.Confidence == cg.Constrained {
			return
		}
	}
	t.Fatal("missing narrowed field read")
}

// +case=Read a discriminant before narrowing. Only receiver loads on paths
// that retain the proof can select a variant-specific member.
// +link=component://docs/frontend/README.md
func TestTypeScriptDiscriminants(t *testing.T) {
	const model = `import type { Tag } from "./tags"
type Kind = Tag
export interface A { kind: "a"; ok: true; code: 1; label: string; onlyA: string; run(): A }
export interface B { kind: Kind; ok: false; code: 2; label: string; onlyB: string }
export type Item = A | B
export type Packet = { id: string } & (A | B)
export interface Pair { current: Packet; other: Packet }`
	const head = `import type { A, Item, Pair } from "./model"
type Cycle = Cycle
function read(x:Item, y:Item, pair:Pair, flag:boolean) {
`
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"alias presence", `const hasA="onlyA" in x; if(hasA) x.onlyA; else x.onlyB`, []string{"A.onlyA", "B.onlyB"}},
		{"alias after check", `const hasA="onlyA" in x, hasB="onlyB" in x; if(hasA===hasB)throw 0; if(hasA)return x.onlyA; x.onlyB`, []string{"A.onlyA", "B.onlyB"}},
		{"alias chain", `const other=!(x.kind==="a"); const a=!other; return a ? x.onlyA : x.onlyB`, []string{"A.onlyA", "B.onlyB"}},
		{"alias short circuit", `const other=x.kind!=="a"; return !other && x.onlyA`, []string{"A.onlyA"}},
		{"alias unrelated write", `const a=pair.current.ok; pair.other=pair.current; if(a)pair.current.onlyA`, []string{"A.onlyA"}},
		{"alias root replaced", `const a="onlyA" in x; if(flag)x=y; if(a)x.onlyA`, nil},
		{"alias back edge", `const a=x.ok; while(flag){if(a)x.onlyA; x=y}`, nil},
		{"alias member replaced", `const a=pair.current.kind==="a"; const p=pair; p.current=pair.other; if(a)pair.current.onlyA`, nil},
		{"alias dynamic write", `const a=x.ok; x[flag?"ok":"code"]=false; if(a)x.onlyA`, nil},
		{"alias captured write", `const a=x.ok; function change(){x=y} change(); if(a)x.onlyA`, nil},
		{"alias mutable", `let a=x.ok; if(a)x.onlyA`, nil},
		{"alias annotated", `const a:boolean=x.ok; if(a)x.onlyA`, nil},
		{"alias shadow", `const a=x.ok; {const a=flag; if(a)x.onlyA}`, nil},
		{"alias captured member", `const a=x.ok; const change=()=>{x.ok=false}; change(); if(a)x.onlyA`, nil},
		{"alias chained write", `const a=x.ok; const b=!a; x.ok=false; if(!b)x.onlyA`, nil},
		{"alias pending", `const a=x.ok; x.onlyA; if(a===flag)x.onlyB; if(a)x.onlyA`, []string{"A.onlyA"}},
		{"alias terminated write", `const a=x.ok; if(flag){x=y; return} if(a)x.onlyA`, []string{"A.onlyA"}},
		{"alias compound initializer", `const a=x.ok || flag; if(a)x.onlyA`, nil},
		{"switch", `switch(x.kind){ case "a": x.onlyA; break; case "b": case "c": x.onlyB; break }`, []string{"A.onlyA", "B.onlyB"}},
		{"switch middle default", `switch(x.kind){case "b":return; default:x.onlyA; break; case "c":x.onlyB}`, []string{"A.onlyA", "B.onlyB"}},
		{"destructuring preserves exclusion", `if(x.kind==="a") return; const {code}=x; x.label`, []string{"B.label"}},
		{"switch bypass", `switch(x.kind){case "c": case "b":return} x.onlyA`, []string{"A.onlyA"}},
		{"switch partial exclusion", `switch(x.kind){case "b":return} x.onlyA`, nil},
		{"switch fallthrough", `switch(x.kind){case "a": x.onlyA; case "b": x.onlyB; x.label; break}`, []string{"A.label", "A.onlyA", "B.label"}},
		{"switch default fallthrough", `switch(x.kind){case "a": x.onlyA; default:x.onlyB}`, []string{"A.onlyA"}},
		{"switch write", `switch(x.kind){case "a": x=y; x.onlyA; break; default: x.kind="a"; x.onlyB}`, nil},
		{"switch nested", `switch(pair.current.kind){case "a":pair.current.onlyA;pair.other.onlyA;break;default:pair.current.onlyB}`, []string{"A.onlyA", "B.onlyB"}},
		{"switch numeric", `switch(x.code){case 1:x.onlyA;break;default:x.onlyB}`, []string{"A.onlyA", "B.onlyB"}},
		{"switch boolean", `switch(x.ok){case false:x.onlyB;break;default:x.onlyA}`, []string{"A.onlyA", "B.onlyB"}},
		{"switch computed write", `switch(x.kind){case (x=y).kind:break; case "a":x.onlyA;break; default:x.onlyB}`, nil},
		{"switch loop exits", `for (;flag;) {switch(x.kind){case "a":continue;default:break} x.onlyB}`, []string{"B.onlyB"}},
		{"switch shadow", `switch(x.kind){case "a": {const x=y; x.onlyA} break; default: x.onlyB}`, []string{"B.onlyB"}},
		{"branches", `if (x.kind === "a") x.onlyA; else x.onlyB`, []string{"A.onlyA", "B.onlyB"}},
		{"reverse", `if ('a' !== x.kind) return; x.onlyA`, []string{"A.onlyA"}},
		{"same tag alternatives", `if(x.kind==="b" || x.kind==="c") x.onlyB`, []string{"B.onlyB"}},
		{"nested alternatives", `if(pair.current.kind==="b" || pair.current.kind==="c") pair.current.onlyB`, []string{"B.onlyB"}},
		{"separate receivers", `if(pair.current.kind==="b" || pair.other.kind==="c") pair.current.onlyB`, nil},
		{"unguarded path", `if(x.kind==="b" || x.kind==="c" || flag) x.onlyB`, nil},
		{"mixed tags", `if(x.kind==="b" || x.code===1) x.onlyB`, nil},
		{"updated after join", `if(x.kind==="b" || x.kind==="c"){ x.kind="a"; x.onlyB }`, nil},
		{"alternatives then refine", `if(x.kind==="a" || x.kind==="b"){ if(x.kind==="a")x.onlyA }`, []string{"A.onlyA"}},
		{"exclude after join", `if(x.kind==="a" || x.kind==="b"){ if(x.kind!=="a")x.onlyB }`, []string{"B.onlyB"}},
		{"negative join", `if(x.kind!=="a" || x.kind!=="b") x.onlyB`, nil},
		// The checker excludes whole constituents. Neither comparison
		// alone excludes the constituent with kind "b" | "c".
		{"exhausted", `if(x.kind==="b" || x.kind==="c") return; x.onlyA`, nil},
		{"exhausted split", `function f(z:A|{kind:"b"}|{kind:"c"}){if(z.kind==="b" || z.kind==="c") return; z.onlyA}`, []string{"A.onlyA"}},
		{"multi", `if (x.kind === "c") x.onlyB; else x.onlyA`, []string{"B.onlyB"}},
		{"negation", `if (!(x.kind === "a")) throw 0; x.run().onlyA`, []string{"A.onlyA", "A.run"}},
		{"number", `return x.code === 2 ? x.onlyB : x.onlyA`, []string{"A.onlyA", "B.onlyB"}},
		{"bool", `return x.ok === false || x.onlyA`, []string{"A.onlyA"}},
		{"optional on both paths", "function f(a:A|{onlyA?:string}){if('onlyA' in a)a.run()}", nil},
		{"optional truth", "function f(a:A|{ok?:false}){if(a.ok)a.onlyA}", nil},
		{"open truth", "function f(a:A|{ok:boolean}){if(a.ok)a.onlyA}", nil},
		{"extends", "interface C extends Missing {other:string} function f(a:A|C){if('onlyA' in a)a.onlyA}", nil},
		{"unlisted property", "function f(a: A | { [k:string]: string; extra:string }){if('missing' in a)a.extra}", nil},
		{"unknown shape only", "interface Extra extends Missing { extra:string } function f(a: A | Extra){if('missing' in a)a.extra}", nil},
		{"dynamic key", "const key='onlyA';if(key in x)x.onlyA", nil},
		{"member join", "if(x.ok && flag)x.onlyA;else x.onlyB; x.onlyA", []string{"A.onlyA"}},
		{"presence exit", "if(!('onlyA' in x))return; x.run().onlyA", []string{"A.onlyA", "A.run"}},
		{"short presence", "return 'onlyA' in x && x.onlyA", []string{"A.onlyA"}},
		{"truth", "if(x.ok) return x.onlyA; x.onlyB", []string{"A.onlyA", "B.onlyB"}},
		{"negate truth", "return !x.ok ? x.onlyB : x.onlyA", []string{"A.onlyA", "B.onlyB"}},
		{"presence", "if ('onlyA' in x) x.onlyA; else x.onlyB", []string{"A.onlyA", "B.onlyB"}},
		{"nested presence", "if ('onlyA' in pair.current) {pair.current.onlyA;pair.other.onlyA}", []string{"A.onlyA"}},
		{"nested truth", "if (!pair.current.ok) return;pair.current.onlyA", []string{"A.onlyA"}},
		{"optional presence", "function f(a: A | {maybe?: string}){if(!('maybe' in a))a.onlyA}", nil},
		{"open presence", "function f(a: A | {[k:string]: string}){if('onlyA' in a)a.onlyA}", nil},
		{"unknown truth", "function f(a: A | {ok: string}){if(a.ok)a.onlyA}", nil},
		{"invalidate", "if('onlyA' in x){x=y;x.onlyA}", nil},
		{"mutate", "if(x.ok){x.ok=false;x.onlyA}", nil},
		{"short", `return x.kind === "a" && x.onlyA`, []string{"A.onlyA"}},
		{"conjunction", `if(x.kind==="a" && flag) x.onlyA; else x.onlyB`, []string{"A.onlyA"}},
		{"disjunction", `if(x.kind!=="a" || flag) return; x.onlyA`, []string{"A.onlyA"}},
		{"loop", `while(x.kind==="a" && flag) { x.onlyA; x=y }`, []string{"A.onlyA"}},
		{"nested", `if(pair.current?.kind==="a"){ pair.current.onlyA; pair.other.onlyA }`, []string{"A.onlyA"}},
		{"alias", `if(x.kind==="a"){ const a=x; a.onlyA }`, []string{"A.onlyA"}},
		{"join", `if(x.kind==="a") x.label; x.label`, []string{"A.label", "A.label", "B.label"}},
		{"invalidated", `if(x.kind==="a"){x=y; x.onlyA}`, nil},
		{"sibling write", `if(pair.current?.kind!=="a")return; pair.other=pair.current; pair.current.onlyA`, []string{"A.onlyA"}},
		{"write through alias", `const alias=pair; if(pair.current.kind==="a"){alias.current=pair.other;pair.current.onlyA}`, nil},
		{"sibling through alias", `const alias=pair; if(pair.current.kind==="a"){alias.other=pair.current;pair.current.onlyA}`, []string{"A.onlyA"}},
		{"dynamic write", `const key=flag?"current":"other"; if(pair.current.kind==="a"){pair[key]=pair.other;pair.current.onlyA}`, nil},
		{"nested write", `if(pair.current.kind==="a"){pair.current.kind="b";pair.current.onlyA}`, nil},
		{"member write", `if(pair.current.kind==="a"){pair.current=pair.other;pair.current.onlyA}`, nil},
		{"shadow", `if(x.kind==="a"){ {const x=y; x.onlyA} y.onlyA; function later(){x.onlyA} }`, nil},
		{"optional", `function f(a: A | { kind?: "b" }){if(a.kind!=="b")a.onlyA}`, nil},
		{"unknown", `function f(a: A | { kind: string }){if(a.kind==="a")a.onlyA}`, nil},
		{"cycle", `function f(a: A | { kind: Cycle }){if(a.kind==="a")a.onlyA}`, nil},
		{"missing", `function f(a: A | { kind: Missing }){if(a.kind==="a")a.onlyA}`, nil},
		{"inline union", `function f(a: A | { kind: "b" | "c" }){if(a.kind==="a")a.onlyA}`, []string{"A.onlyA"}},
		{"loose", `if(x.kind=="a") x.onlyA`, nil},
		{"callback", `function f(xs:Item[]){return xs.map(it=>it.kind==="a"?it.onlyA:it.onlyB)}`, []string{"A.onlyA", "B.onlyB"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
				for _, ext := range []string{".ts", ".tsx"} {
					path := "read" + ext
					g, _, err := cg.Analyze(t.Context(), "flow", []cg.Document{
						{Path: "tags.ts", Content: []byte(`export type Tag = "b" | "c"`)},
						{Path: "model.ts", Content: []byte(model)},
						{Path: path, Content: []byte(head + tc.body + "}")},
					}, cg.Options{Level: level})
					if err != nil {
						t.Fatal(err)
					}
					var got []string
					for _, r := range g.Relations() {
						if r.Location.Path != path || (r.Kind != cg.Reads && r.Kind != cg.Calls) {
							continue
						}
						n, _ := g.Node(r.Target)
						switch n.Name {
						case "onlyA", "onlyB", "label", "run", "extra":
							if n.Location.Path != "model.ts" || r.Confidence != cg.Constrained || (n.Name == "run") != (r.Kind == cg.Calls) {
								t.Fatalf("unexpected proof: %v", r)
							}
							got = append(got, n.QualifiedName)
						}
					}
					slices.Sort(got)
					if !slices.Equal(got, tc.want) {
						t.Fatalf("%s %s got %v, want %v", level, ext, got, tc.want)
					}
				}
			}
		})
	}
}

// +case=Only a guard on the same value at every continuing predecessor
// can remove an absent property from the receiver of a cross-file call.
// +link=component://docs/compiler/analysis.md#空值收窄
func TestNullishNarrowing(t *testing.T) {
	const model = `export class Row { ready=true; save(){} onlyA(){} }
export class Other { save(){} }`
	const head = `import {Row,Other} from "../model/items"
export function run(row:Row, other:Other, flag:boolean, key:string) {
 const x = flag ? {item:row, alt:row} : {}
 const item = x.item
 `
	row := []string{"Row.save"}
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"alias nullish", "const absent=item==null; if(absent)return; item.save()", row},
		{"truth", "if(item) item.save()", row},
		{"guarded chain", "if(item?.ready)item.save()", row},
		{"chain equality", "if(x.item?.ready===true)x.item.save()", row},
		{"chain missing", "if(x.item?.ready===undefined)x.item.save()", nil},
		{"chain strict null", "if(item?.ready!==null)item.save()", nil},
		{"chain defined", "if(item?.ready!==undefined)item.save()", row},
		{"short circuited", "if(item===undefined)item?.save()", nil},
		{"parentheses", "if((item)!==(undefined))item.save()", row},
		{"exit", "if(!item)return; item.save()", row},
		{"negated else", "if(!item){}else item.save()", row},
		{"and", "item && item.save()", row},
		{"or", "!item || item.save()", row},
		{"ternary", "return item ? item.save() : null", row},
		{"loop", "while(item){item.save();break}", row},
		{"throw", "if(item===undefined)throw 0; item.save()", row},
		{"reverse", "if(undefined!==item)item.save()", row},
		{"loose null", "if(item!=null)item.save()", row},
		{"loose undefined", "if(undefined==item)return; item.save()", row},
		{"strict null", "if(item!==null)item.save()", nil},
		{"strict pair", "if(item!==null && item!==undefined)item.save()", row},
		{"shadowed undefined", "{const undefined=row; if(item!==undefined)item.save()}", nil},
		{"null branch", "if(item===undefined)item.save()", nil},
		{"falsy", "if(!item)item.save()", nil},
		{"unguarded join", "if(item){} item.save()", nil},
		{"partial path", "if(flag && !item)return; item.save()", nil},
		{"mixed proofs", "if(flag){if(!item)return}else if(item===undefined)return; item.save()", row},
		{"different exclusions", "if(flag){if(item===null)return}else if(item===undefined)return; item.save()", nil},
		{"guarded alias", "if(item){const v=item; v.save()}", row},
		{"unguarded alias", "const v=item; if(item)v.save()", nil},
		{"shadowed receiver", "if(item){const item=x.alt; item.save()}", nil},
		{"reassignment", "let v=x.item; if(v){v=x.alt; v.save()}", nil},
		{"path", "if(x.item)x.item.save()", row},
		{"path exit", "if(x.item==null)return; x.item.save()", row},
		{"nested path", "const box={x}; if(box.x.item!==undefined)box.x.item.save()", row},
		{"other path", "if(x.item)x.alt.save()", nil},
		{"other root", "const y=x; if(x.item)y.item.save()", nil},
		{"static key", "if(x['item'])x.item.save()", row},
		{"computed key", "if(x[key])x.item.save()", nil},
		{"dotted key", "const box={x,'x.item':row}; if(box['x.item'])box.x.item.save()", nil},
		{"mutated path", "if(x.item){x.item=x.alt; x.item.save()}", nil},
		{"array element", "const items=[item]; if(items)items[0].save()", nil},
		{"array receiver", "const a=flag?{items:[row]}:{}; if(a.items)a.items[0].save()", row},
		{"all present", "const u=flag?{item:row}:key?{item:other}:{}; if(u.item)u.item.save()", []string{"Other.save", "Row.save"}},
		{"partial operation", "const u=flag?{item:row}:key?{item:other}:{}; if(u.item)u.item.onlyA()", nil},
		{"unresolved", "const u=flag?{item:row}:missing(); if(u.item)u.item.save()", nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, "export {}", head+tc.body+"\n}", tc.want) })
	}
}

// +case=Only a successful predicate on the live argument supplies the declared type.
// +link=component://docs/frontend/typescript.md#联合类型的条件收窄
func TestTypeScriptPredicateFlow(t *testing.T) {
	const model = `export class Row { save() {} }
export class Child extends Row { save() {} }`
	const api = `import { Row } from "../model/items"
export function isRow(value: unknown): value is Row { return value instanceof Row }
export function second(flag: unknown, value: unknown): value is Row { return isRow(value) }
export function first(value: unknown, flag: unknown): value is Row { return isRow(value) }
export function rows(value: unknown): value is Row[] { return Array.isArray(value) }
export function ordinary(value: unknown): boolean { return isRow(value) }
export function isEvent(value: unknown): value is {kind:"ok";row:Row} | {kind:"empty"} { return true }`
	const head = `import { isRow as check, second, first, rows, ordinary, isEvent } from "../api/list"
import type { Row as Actual, Child } from "../model/items"
interface Row { save(): void }
export function run(x:unknown, y:unknown, flag:boolean, child:Child) { `
	checkModelCalls(t, model, api, head+"if(check(child)) child.save() }", []string{"Child.save"})
	for _, tc := range []struct {
		name, body string
		want       bool
	}{
		{"declaring scope", "if (check(x)) x.save()", true},
		{"negative exit", "if (!check(x)) return; x.save()", true},
		{"additional discriminant", "if (isEvent(x) && x.kind==='ok') x.row.save()", true},
		{"alias write", "const alias=x; if (check(x)) { alias.save=y; x.save() }", false},
		{"ambiguous call", "const test=flag?check:ordinary; if(test(x)) x.save()", false},
		{"short circuit", "check(x) && x.save()", true},
		{"conditional", "return check(x) ? x.save() : null", true},
		{"loop", "for (const item of [x,y]) { if (!check(item)) continue; item.save() }", true},
		{"second argument", "if (second(y,x)) x.save()", true},
		{"wrong argument", "if (second(x,y)) x.save()", false},
		{"later write", "if (first(x,x=y)) x.save()", false},
		{"array layer", "if (rows(x)) x[0].save()", true},
		{"local arrow", "const valid = (v:unknown): v is Actual => check(v); if (valid(x)) x.save()", true},
		{"normal boolean", "if (ordinary(x)) x.save()", false},
		{"shadowed", "const check = ordinary; if (check(x)) x.save()", false},
		{"false edge", "if (!check(x)) x.save()", false},
		{"bypass", "if (flag || check(x)) x.save()", false},
		{"reassigned", "if (check(x)) { x = y; x.save() }", false},
		{"member mutation", "if (check(x)) { x.save = y; x.save() }", false},
		{"spread", "if (check(...[x])) x.save()", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var want []string
			if tc.want {
				want = []string{"Row.save"}
			}
			checkModelCalls(t, model, api, head+tc.body+" }", want)
		})
	}
}

// +case=Only normal completion proves an assertion. A bypass, a throw,
// a later write or an ignored boolean predicate cannot supply the target.
// +link=component://docs/frontend/typescript.md#联合类型的条件收窄
func TestTypeScriptAssertionFlow(t *testing.T) {
	const model = `export class Row { save() {} }
export class Child extends Row { save() {} }`
	const api = `import {Row} from "../model/items"
export function isRow(x:unknown): x is Row { return x instanceof Row }
export function requireRow(x:unknown, label?:unknown): asserts x is Row {
  if (!isRow(x)) throw new Error()
}
export function ensure(label:string, test:unknown): asserts test {
  if (!test) throw new Error()
}
export function verify(x:unknown): asserts x is {id:string} { if(!x) throw new Error() }
export function validate(label:string, value:unknown): asserts value is Row {
  requireRow(value)
}`
	const head = `import {isRow, requireRow as check, ensure, validate, verify} from "../api/list"
import {Row as Actual} from "../model/items"
interface Row { save(): void }
export function use(x:unknown, y:unknown, flag:boolean, raw:string, rows:Record<string,Actual>) { `
	for _, tc := range []struct {
		name, body string
		want       bool
	}{
		{"inferred alias", `const alias=check; alias(x); x.save()`, false},
		{"record", `const v={id:raw,item:new Actual()}; verify(v); v.item.save()`, true},
		{"factory", `function make(){return {id:raw,item:new Actual()}} const v=make(); verify(v); v.item.save()`, true},
		{"erased object", `const v=new Actual() as any; v.save()`, false},
		{"write through erased alias", `const a=JSON.parse(raw); const b=a as any; b.item=new Actual(); a.item.save()`, true},
		{"write before erasure", `const a=JSON.parse(raw); a.item=new Actual(); const b=a as any; b.item.save()`, true},
		{"asserted alias", `const a=JSON.parse(raw); const b=a as {item:Actual}; b.item=new Actual(); a.item.save()`, true},
		{"reassigned alias", `const a=JSON.parse(raw); let b=a as any; b={}; b.item=new Actual(); a.item.save()`, false},
		{"erased decoded", `const v=JSON.parse(raw) as any; check(v); v.save()`, true},
		{"import and position", `validate(raw,x); x.save()`, true},
		{"decoded", `const value=JSON.parse(raw); check(value); value.save()`, true},
		{"condition predicate", `ensure(raw,isRow(x)); x.save()`, true},
		{"condition class", `ensure(raw,x instanceof Actual); x.save()`, true},
		{"condition scalar", `ensure(raw,typeof x === "string"); rows[x].save()`, true},
		{"negated condition", `ensure(raw,!(typeof x !== "string")); rows[x].save()`, true},
		{"condition alias", `const valid=typeof x === "string"; ensure(raw,valid); rows[x].save()`, true},
		{"both paths", `if(flag) check(x); else validate(raw,x); x.save()`, true},
		{"caught", `try { check(x) } catch {} x.save()`, false},
		{"catch exits", `try { check(x) } catch { return } x.save()`, true},
		{"wrong position", `validate(raw,y); x.save()`, false},
		{"bypass", `if(flag) check(x); x.save()`, false},
		{"ignored test", `isRow(x); x.save()`, false},
		{"test assertion", `if(check(x)) x.save()`, false},
		{"ordinary call", `isRow(typeof x === "string"); rows[x].save()`, false},
		{"later write", `check(x,x=y); x.save()`, false},
		{"rebound", `check(x); x=y; x.save()`, false},
		{"member invalidated", `check(x); x.save=y; x.save()`, false},
		{"optional", `check?.(x); x.save()`, false},
		{"spread", `check(...[x]); x.save()`, false},
		{"shadow", `const check=isRow; check(x); x.save()`, false},
		{"callback", `[x].filter(check)[0].save()`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var want []string
			if tc.want {
				want = []string{"Row.save"}
			}
			checkModelCalls(t, model, api, head+tc.body+" }", want)
		})
	}
}

// +case=The nullable annotation determines field declarations even when
// the closure runs later. It cannot distinguish variants or select a method.
// +link=component://docs/frontend/typescript.md#联合类型的条件收窄
func TestDeclaredCaptureReads(t *testing.T) {
	const model = `export interface Row { id: string }
export interface Entry { kind: "entry"; row: Row; note: string; save(): void }
export interface Other { kind: "other"; row: Row }
export interface Fields { row: Row }
export type Result = Fields & ({ kind: "ok"; detail: string } | { kind: "empty"; detail?: string })`
	const use = `import type { Entry, Other, Result } from "./model"
export function shared(input: Result) {
  let result: Result | undefined
  result = input
  const size = result.detail?.length
  return { size, row: result.row }
}
export function reader(first: Entry) {
  let current: Entry | undefined
  function read() {
    if (!current) return
    current.save()
    return current.row.id
  }
  current = first
  return read
}
export function nested(input: { item: Entry | Other }) {
  let box: { item: Entry | Other } | undefined
  function read() {
    if (box?.item.kind === "entry") return [box.item.row, box.item.note]
  }
  box = input
  return read
}
export function replace(input: Entry, other: Other) {
  let choice: Entry | Other | undefined
  function read() {
    if (choice?.kind === "entry") return choice.row
  }
  function ambiguous() {
    if (choice) return choice.row
  }
  choice = input
  choice = other
  return { read, ambiguous }
}`
	checkMemberReads(t, model, use, "row", map[string]string{
		"current.row": "Entry.row",
		"result.row":  "Fields.row",
	}, cg.Constrained)
	checkMemberReads(t, model, use, "id", map[string]string{"current.row.id": "Row.id"}, cg.Constrained)
	checkMemberReads(t, model, use, "note", map[string]string{"box.item.note": "Entry.note"}, cg.Constrained)
	checkMemberReads(t, model, use, "save", nil, cg.Constrained)
}
