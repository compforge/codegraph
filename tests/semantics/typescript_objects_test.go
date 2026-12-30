package semantics_test

import (
	"slices"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=An inferred property can supply a cross-document call without
// manufacturing a declaration for its anonymous container.
// +link=component://docs/compiler/analysis.md#对象字面量
func TestTypeScriptObjectLiteral(t *testing.T) {
	const model = `export class A { save() {} onlyA() {} }
export class B { save() {} }`
	const api = `import { A, B } from "../model/items"
export function make() {
  const row = new A()
  return { row, other: new B(), details: { 'item': row }, unknown: missing(), getRow() { return row } }
}
export function wrap<T>(value: T) { return { value } }
export function copy<T>(x: T) { return { ...x } }
export function spread() { return { ...make(), other: new A() } }
export function typed(src: {row:B}) { return {...src} }
export function optional(src: {row?:B}) { return {row:new A(), ...src} }
export function written(): {row:B} { return { row:new A() } }`
	const head = `import { make, wrap, copy, spread, typed, optional, written } from "../api/list"
export function run(flag:boolean, key:string, mystery:unknown) {
  const a = make().row, b = make().other;
`
	a, b := []string{"A.save"}, []string{"B.save"}
	for _, tc := range []struct {
		name, use string
		want      []string
	}{
		{"shorthand", "make().row.save()", a},
		{"nested", "make().details.item.save()", a},
		{"method", "make().getRow().save()", a},
		{"generic", "wrap(a).value.save(); wrap(b).value.save()", []string{"A.save", "B.save"}},
		{"nested generic", "copy(copy(make())).row.save()", a},
		{"spread generic", "copy(make()).row.save()", a},
		{"spread", "spread().row.save()", a},
		{"last write", "spread().other.save()", a},
		{"duplicate", "const obj = {x:a, x:b}; obj.x.save()", b},
		{"spread override", "const obj = {row:b, ...make()}; obj.row.save()", a},
		{"absent", "const obj = {x:b, ...make()}; obj.x.save()", b},
		{"known spread", "typed({row:b}).row.save()", b},
		{"optional", "optional({}).row.save()", nil},
		{"unknown spread", "const obj = {x:a, ...mystery}; obj.x.save()", nil},
		{"computed", "const obj = {x:a, [key]:b}; obj.x.save()", nil},
		{"override unknown", "const obj = {...mystery, [key]:b, x:a}; obj.x.save()", a},
		{"cycle", "const obj = {x:a, ...obj}; obj.x.save()", nil},
		{"destructure", "const { row } = make(); row.save()", a},
		{"union", "const obj = flag ? {x:a} : {x:b}; obj.x.save()", []string{"A.save", "B.save"}},
		{"partial", "const obj = flag ? {x:a} : {y:b}; obj.x.save()", nil},
		{"type query", "const r: ReturnType<typeof make>['row'] = a; r.save()", a},
		{"written", "written().row.save()", b},
		{"array", "[make()].map(x => ({data:x.row}))[0].data.save()", a},
		{"missing", "make().unknown.save()", nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.use+"\n}", tc.want) })
	}
}

// +case=Reads and writes target the winning key. A callee read alone cannot prove dispatch.
// +link=component://docs/compiler/analysis.md#对象字面量
func TestTypeScriptLiteralPropertyTargets(t *testing.T) {
	const model = `export function make() {
  const row = 1
  return { row, nested: { 'id': row }, count: 1, run: unknownFn, unused: 2 }
}
export function copy() { return { ...make(), count: 2 } }`
	const use = `import { make, copy } from "../model/items"
export function use(flag:boolean, rest:unknown) {
  const item = copy()
  item.count = 3
  item.run()
  const mixed = flag ? make() : { other: 0 }
  const hidden = { ...make(), ...rest }
  return [item.row, item.nested.id, mixed.row, hidden.row]
}`
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		docs := []cg.Document{{Path: "model/items.ts", Content: []byte(model)}, {Path: "app/use.ts", Content: []byte(use)}}
		g, report, err := cg.Analyze(t.Context(), "properties", docs, cg.Options{Level: level, Admission: cg.AnalysisAdmission()})
		if err != nil {
			t.Fatal(err)
		}
		want := map[int]int{
			strings.Index(use, "count"):  strings.Index(model, "count: 2"),
			strings.Index(use, "run"):    strings.Index(model, "run:"),
			strings.Index(use, "row"):    strings.Index(model, "row,"),
			strings.Index(use, "nested"): strings.Index(model, "nested:"),
			strings.Index(use, "id,"):    strings.Index(model, "'id'"),
		}
		for _, r := range g.Relations() {
			if r.Location.Path != "app/use.ts" {
				continue
			}
			n, _ := g.Node(r.Target)
			if n.Kind != cg.Property {
				continue
			}
			at := r.Location.StartByte
			key, ok := want[at]
			kind := cg.Reads
			if n.Name == "count" {
				kind = cg.Writes
			}
			if !ok || n.NameLocation == nil || n.NameLocation.Path != "model/items.ts" || n.NameLocation.StartByte != key || r.Kind != kind || r.Confidence != cg.Constrained {
				t.Fatalf("%s unexpected %s at %d -> %s %+v", level, r.Kind, at, n.Name, n.NameLocation)
			}
			if n.Name == "nested" && (n.Location.StartByte != key || n.Location.EndByte != key+len("nested: { 'id': row }") || n.NameLocation.EndByte != key+len("nested")) {
				t.Fatalf("%s expected complete property and separate key, got %+v %+v", level, n.Location, n.NameLocation)
			}
			checkDependencyEvidence(t, g, r.ID)
			delete(want, at)
		}
		if len(want) != 0 {
			t.Fatalf("%s missing %v, diagnostics %+v", level, want, report.Gaps())
		}
		gaps := map[int]string{
			strings.Index(use, "item.run()"):                  "dynamic_call",
			strings.Index(use, "mixed.row") + len("mixed."):   "unresolved_reference",
			strings.Index(use, "hidden.row") + len("hidden."): "unresolved_reference",
		}
		for _, d := range report.Gaps() {
			if d.Location.Path == "app/use.ts" && gaps[d.Location.StartByte] == d.Code {
				delete(gaps, d.Location.StartByte)
			}
		}
		if len(gaps) != 0 {
			t.Fatalf("%s missing diagnostics %v, got %+v", level, gaps, report.Gaps())
		}
	}
}

// +case=One key reached through two spreads is one candidate alongside a distinct declared member.
// +link=component://docs/compiler/analysis.md#对象字面量
func TestTypeScriptUnionPropertyOrigins(t *testing.T) {
	const model = `export interface Item { id: number }
export function make() { return { id: 1, unused: 2 } }`
	const use = `import { Item, make } from "../model/items"
export function use(x: Item, flag: boolean, other: boolean) {
  const item = flag ? x : other ? { ...make() } : { ...make(), extra: 1 }
  return item.id
}`
	checkPropertyOrigins(t, model, use, "id: number")
}

// +case=Distinct fields in the same alias keep their own source offsets.
// +link=component://docs/frontend/typescript.md#联合与交叉类型
func TestOptionalUnionPropertyOrigins(t *testing.T) {
	const model = `export type Result<T> = { id: 1 } | { id?: T }`
	const use = `import type {Result} from "../model/items"
export function read(result: Result<string>) { return result.id }`
	checkPropertyOrigins(t, model, use, "id?: T")
}

// +case=Each reachable key retains its own cross-document evidence.
// A missing branch falls back to the earlier property without a synthetic key.
// +link=component://docs/compiler/analysis.md#成员值流
func TestOptionalSpreadEvidence(t *testing.T) {
	const model = `export function get(flag:boolean) {
  return {id: 0, ...(flag ? {id: 1} : {})}
}`
	const use = `import {get} from "../model/items"
export function run(flag:boolean){return get(flag).id}`
	checkPropertyOrigins(t, model, use, "id: 0")
}

func checkPropertyOrigins(t *testing.T, model, use, first string) {
	t.Helper()
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		docs := []cg.Document{{Path: "model/items.ts", Content: []byte(model)}, {Path: "app/use.ts", Content: []byte(use)}}
		g, _, err := cg.Analyze(t.Context(), "origins", docs, cg.Options{Level: level})
		if err != nil {
			t.Fatal(err)
		}
		// Claim each real key once, then match the reads against those nodes.
		want := map[int]bool{strings.Index(model, first): false, strings.Index(model, "id: 1"): false}
		for _, n := range g.Nodes() {
			if n.Kind != cg.Property {
				continue
			}
			if n.Name != "id" || n.NameLocation == nil || n.NameLocation.Path != "model/items.ts" {
				t.Fatalf("unexpected property %+v", n)
			}
			start := n.NameLocation.StartByte
			if seen, ok := want[start]; !ok || seen {
				t.Fatalf("unexpected or duplicate key %+v", n)
			}
			want[start] = true
		}
		for _, r := range g.Relations() {
			if r.Location.Path != "app/use.ts" || r.Location.StartByte != strings.LastIndex(use, "id") || r.Kind != cg.Reads {
				continue
			}
			n, _ := g.Node(r.Target)
			if n.NameLocation == nil || n.NameLocation.Path != "model/items.ts" || !want[n.NameLocation.StartByte] || r.Confidence != cg.Constrained {
				t.Fatalf("unexpected target %+v", n)
			}
			checkDependencyEvidence(t, g, r.ID)
			delete(want, n.NameLocation.StartByte)
		}
		if len(want) != 0 {
			t.Fatalf("%s missing keys %v", level, want)
		}
	}
}

// +case=Both the inherited declaration and the key of a conditional copy
// can supply the same read. An omitted key has no proof on the first path.
// +link=component://docs/compiler/analysis.md#接收者绑定
func TestFilteredBaseAndLiteralSources(t *testing.T) {
	const model = `export interface Fields { title:string; hidden:string }
export interface View extends Omit<Fields,"hidden"> { }`
	const use = `import type {View} from "../model/items"
export function use(view:View,flag:boolean) {
  let current = view
  if (flag) current = {title: "local",hidden:"extra"}
  return [current.title,current.hidden]
}`
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		docs := []cg.Document{{Path: "model/items.ts", Content: []byte(model)}, {Path: "app/use.ts", Content: []byte(use)}}
		g, _, err := cg.Analyze(t.Context(), "copies", docs, cg.Options{Level: level, Admission: cg.AnalysisAdmission()})
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]int{"model/items.ts": strings.Index(model, "title:"), "app/use.ts": strings.Index(use, "title:")}
		for _, r := range g.Relations() {
			if r.Kind == cg.Extends && r.Location.Path == "model/items.ts" {
				t.Fatal("unfiltered inheritance", r)
			}
			if r.Kind != cg.Reads || r.Location.Path != "app/use.ts" || r.Location.StartByte < strings.Index(use, "return [") {
				continue
			}
			n, _ := g.Node(r.Target)
			if n.Kind != cg.Property {
				continue
			}
			pos, ok := want[n.Location.Path]
			if !ok || n.NameLocation == nil || n.NameLocation.StartByte != pos || r.Location.StartByte != strings.Index(use, ".title")+1 || r.Confidence != cg.Constrained {
				t.Fatalf("%s unexpected source: %+v -> %+v", level, r, n.NameLocation)
			}
			if n.Location.Path == "model/items.ts" {
				checkDependencyEvidence(t, g, r.ID)
			}
			delete(want, n.Location.Path)
		}
		if len(want) > 0 {
			t.Fatalf("%s missing %v", level, want)
		}
	}
}

// +case=Only missing keys on fresh alternatives can widen a read.
// Unknown operands and explicit unions still need a complete proof.
// +link=component://docs/compiler/analysis.md#对象字面量
func TestObjectLiteralWidening(t *testing.T) {
	const model = `export class Row {save(){} onlyA(){}}
export class Other {save(){}}`
	const api = `import {Row} from "../model/items"
export function make(row:Row){return {item:row}}
export function choose<T>(flag:boolean,row:T){return flag?{item:row}:{}}
export interface Result {item?:Row; label:string}
export function read():Result{throw 0}`
	const head = `import {Row,Other} from "../model/items"
import {make,choose,read} from "../api/list"
export function use(flag:boolean, key:string, row:Row, other:Other, unknownValue:unknown) {
`
	row := []string{"Row.save"}
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"optional", "const x=flag?{item:row}:{}; x.item?.save()", row},
		{"reverse", "const x=flag?{label:'no'}:{item:row,label:'yes'}; x.item?.save()", row},
		{"alias", "const x=flag?{item:row}:{}; const value=x.item; value?.save()", row},
		{"pattern", "const x=flag?{item:row}:{}; const {item}=x; item?.save()", row},
		{"subscript", "const x=flag?{item:row}:{}; x['item']?.save()", row},
		{"assertion", "const x=flag?{item:row}:{}; x.item!.save()", row},
		{"type query", "const x=flag?{item:row}:{}; const a:NonNullable<typeof x['item']>=row; a.save()", row},
		{"nested", "const x=flag?{item:row}:key?{}:{item:other}; x.item?.save()", []string{"Other.save", "Row.save"}},
		{"array", "const xs=[{}, {item:row}]; xs[0].item?.save()", row},
		{"returned", "choose(flag,row).item?.save()", row},
		{"fallback", "const x=flag?{item:row}:{}; (x.item??other).save()", []string{"Other.save", "Row.save"}},
		{"nested property", "const x=flag?{data:{item:row}}:{data:{}}; x.data.item?.save()", row},
		{"parenthesized", "const x=flag?({item:row}):({}); x.item?.save()", row},
		{"nested absent", "const x=flag?{item:row}:key?{}:{other}; x.item?.save()", row},
		{"queried binding", "const values=[row]; const groups=new Map<string, typeof values>(); groups.get(key)?.[0].save()", row},
		{"queried shadow", "const values=[row]; {const values=[other]; const x:typeof values=missing; x[0].save()}", []string{"Other.save"}},
		{"incompatible contract", "const x=flag?read():{label:1}; x.item?.save()", nil},
		{"unknown contract", "const x=flag?read():{label:missing()}; x.item?.save()", nil},
		{"optional contract", "const x=flag?read():{label:'no'}; x.item?.save()", row},
		{"no guard", "const x=flag?{item:row}:{}; x.item.save()", nil},
		{"guard on wrong receiver", "const x=flag?{item:row}:{}; x?.item.save()", nil},
		{"not all callable", "const x=flag?{item:row}:key?{}:{item:other}; x.item?.onlyA()", nil},
		{"absent everywhere", "const x=flag?{other}:{}; x.item?.save()", nil},
		{"written", "const x:{item:Row}|{other:Other}=missing; x.item?.save()", nil},
		{"flow join", "let x={}; if(flag)x={item:row}; x.item?.save()", nil},
		{"named", "const empty={}; const x=flag?{item:row}:empty; x.item?.save()", nil},
		{"returned operand", "const x=flag?make(row):{other}; x.item?.save()", nil},
		{"unresolved", "const x=flag?{item:row}:missing(); x.item?.save()", nil},
		{"missing value", "const x=flag?{item:row}:key?{}:{item:missing()}; x.item?.save()", nil},
		{"spread", "const x=flag?{item:row}:{...unknownValue}; x.item?.save()", nil},
		{"computed", "const x=flag?{item:row}:{[key]:other}; x.item?.save()", nil},
		{"incomplete contract", "const x=flag?read():{}; x.item?.save()", nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.body+"\n}", tc.want) })
	}
}

// +case=A widened property has one real key. The absent branch supplies
// neither a property declaration nor an additional graph target.
// +link=component://docs/compiler/analysis.md#对象字面量
func TestOptionalPropertyEvidence(t *testing.T) {
	const model = `export class Row {save(){}}
export function get(flag:boolean){return flag?{item:new Row()}:{} }`
	const use = `import {get} from "../model/items"
export function run(flag:boolean){get(flag).item?.save()}`
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		docs := []cg.Document{{Path: "model/items.ts", Content: []byte(model)}, {Path: "app/use.ts", Content: []byte(use)}}
		g, report, err := cg.Analyze(t.Context(), "optional", docs, cg.Options{Level: level, Admission: cg.AnalysisAdmission()})
		if err != nil {
			t.Fatal(err)
		}
		want := map[int]cg.RelationKind{strings.LastIndex(use, "item"): cg.Reads, strings.Index(use, "get(flag)"): cg.Calls}
		for _, r := range g.Relations() {
			if r.Location.Path != "app/use.ts" || r.Kind != cg.Reads && r.Kind != cg.Calls {
				continue
			}
			n, _ := g.Node(r.Target)
			if n.Name != "item" && n.Name != "save" {
				continue
			}
			if want[r.Location.StartByte] != r.Kind || n.NameLocation == nil || n.NameLocation.Path != "model/items.ts" || n.NameLocation.StartByte != strings.Index(model, n.Name) || r.Confidence != cg.Constrained {
				t.Fatalf("%s unexpected evidence: %+v -> %+v", level, r, n)
			}
			checkDependencyEvidence(t, g, r.ID)
			delete(want, r.Location.StartByte)
		}
		if len(want) > 0 {
			t.Fatalf("%s missing %v: %+v", level, want, report.Gaps())
		}
	}
}

// +case=Reading a guarded optional field only needs the outer type of an
// empty sibling array. An unresolved element still cannot supply a target.
// +link=component://docs/compiler/analysis.md#缺失属性与类型拓宽
func TestOptionalMemberBranches(t *testing.T) {
	const model = `export class Row { save() {} }`
	const api = `import {Row} from "../model/items"
import type {Entry} from "vendor"
export interface Page { row?: Row; entries: Entry[]; message?: string }
export function nested(): {row?:Row; entries:{items:Entry[]}} {throw 0}
export function page(): Page { throw 0 }
export async function fetch(): Promise<Page> { throw 0 }
export type Choice = {row: Row} | {row?: undefined}
export function choose(): Choice { throw 0 }
export type PageRows = Row[]
export function cached(): {row?:Row; entries:PageRows} {throw 0}
export function meta(): {row?:Row; entries:string} {throw 0}`
	const head = `import {Row} from "../model/items"
import {page, fetch, choose, cached, meta, nested} from "../api/list"
export async function use(flag:boolean, other:boolean, key:string) {
`
	row := []string{"Row.save"}
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"empty array", "const p=flag?page():{entries:[]}; p.row?.save()", row},
		{"nested fallback", "const p=flag?page():other?await fetch():{entries:[],message:`absent ${key}`}; if(p.row) p.row.save()", row},
		{"aliased array", "const p=flag?cached():{entries:[]}; p.row?.save()", row},
		{"non-array contract", "const p=flag?meta():{entries:[]}; p.row?.save()", nil},
		{"declared null", "const p:{row:Row}|{row:null}=missing; p.row?.save()", row},
		{"incompatible sibling", "const p=flag?page():{entries:[],message:1}; p.row?.save()", nil},
		{"nonempty unknown", "const p=flag?page():{entries:[missing()]}; p.row?.save()", nil},
		{"alias unknown", "const p=flag?page():{entries:[missing()]}; const q=(p); q.row?.save()", nil},
		{"alias empty", "const p=flag?page():{entries:[]}; const q=(p); q.row?.save()", row},
		{"fallback alias unknown", "const alt={entries:[missing()]}; const p=flag?page():alt; p.row?.save()", nil},
		{"fallback alias retains union", "const alt={entries:[]}; const p=flag?page():alt; p.row?.save()", nil},
		{"nested unknown", "const p=flag?nested():{entries:{items:[missing()]}}; p.row?.save()", nil},
		{"nested empty", "const p=flag?nested():{entries:{items:[]}}; p.row?.save()", row},
		{"nested independent row", "const p=flag?nested():{row:new Row(),entries:{items:[missing()]}}; p.row?.save()", row},
		{"known element", "const p=flag?cached():{entries:[new Row()]}; p.row?.save()", row},
		{"missing row value", "const p=flag?page():{row:missing(),entries:[]}; p.row?.save()", nil},
		{"independent row", "const p=flag?page():{row:new Row(),entries:[missing()]}; p.row?.save()", row},
		{"unknown element", "const p=flag?page():{entries:[]}; p.entries[0].save()", nil},
		{"without guard", "const p=flag?page():{entries:[]}; p.row.save()", nil},
		{"explicit undefined", "const x=choose().row; if(x) x.save()", row},
		{"absent path", "const x=choose().row; if(x===undefined) x?.save()", nil},
		{"unknown field", "const x=flag?{row:missing()}:{}; x.row?.save()", nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.body+"\n}", tc.want) })
	}
}

// +case=Read the property declarations retained by the checker after
// subtype reduction. An unresolved sibling can change which record
// survives without erasing the selected field's source location.
// +link=component://docs/compiler/analysis.md#缺失属性与类型拓宽
func TestCommonRecordProperty(t *testing.T) {
	const head = `interface Item {size:string | number; raw:unknown; note?:string}
function isItem(x:unknown):x is Item {return true}
export function use(value:{size:number,rank:number}|undefined, ids:number[], x:unknown, ready:Item){
`
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"guarded record", "const item=isItem(x)?x:{raw:x,size:typeof x==='number'?x:String(x)}; return item.size", []string{"size:string"}},
		{"existing named union", "return (x?{raw:x,size:0}:ready).size", []string{"size:string"}},
		{"explicit union", "const item:Item|{raw:unknown,size:0}=missing; return item.size", []string{"size:string", "size:0"}},
		{"extra key", "const item=isItem(x)?x:{raw:x,size:0,other:1}; return item.size", []string{"size:string", "size:0"}},
		{"missing key", "const item=isItem(x)?x:{size:0}; return item.size", []string{"size:string", "size:0"}},
		{"incompatible key", "const item=isItem(x)?x:{raw:x,size:true}; return item.size", []string{"size:string", "size:true"}},
		{"fallback", "return (value ?? {size:0,rank:1}).size", []string{"size:number"}},
		{"mixed", "return (value ?? {size:0,rank:'x'}).size", []string{"size:number", "size:0"}},
		{"unknown", "return (value ?? {size:0,rank:missing}).size", []string{"size:0"}},
		{"sibling literals", "return [{size:1},{size:2},{size:3}][0].size", []string{"size:1", "size:2", "size:3"}},
		{"different keys", "return [{size:1},{size:2,n:1}][0].size", []string{"size:1", "size:2"}},
		{"mapped", "return [{size:'a'}, ...ids.map(i=>({size:String(i)}))][0].size", []string{"size:'a'"}},
		{"shadowed", "const String=(i:number)=>i; return [{size:'a'}, ...ids.map(i=>({size:String(i)}))][0].size", []string{"size:'a'", "size:String"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := head + tc.body + "\n}"
			for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
				for _, path := range []string{"use.ts", "use.tsx"} {
					g, _, err := cg.Analyze(t.Context(), "common", []cg.Document{{Path: path, Content: []byte(src)}}, cg.Options{Level: level})
					if err != nil {
						t.Fatal(err)
					}
					want := map[int]bool{}
					// O1 omits standalone reads with only same-file targets.
					// O2 must retain every root selected by the checker.
					if level == analysis.O2 {
						for _, part := range tc.want {
							want[strings.Index(src, part)] = true
						}
					}
					for _, r := range g.Relations() {
						if r.Kind != cg.Reads || r.Location.StartByte != strings.LastIndex(src, "size") {
							continue
						}
						n, _ := g.Node(r.Target)
						if n.NameLocation == nil || n.NameLocation.Path != path || !want[n.NameLocation.StartByte] {
							t.Fatalf("%s %s unexpected target %+v", level, path, n.NameLocation)
						}
						delete(want, n.NameLocation.StartByte)
					}
					if len(want) > 0 {
						t.Fatalf("%s %s missing targets %v", level, path, want)
					}
				}
			}
		})
	}
}

// +case=An optional field has a stable declaration even when absent at runtime.
// The write survives missing type declarations. A callback read alone cannot prove dispatch.
// +link=component://docs/frontend/typescript.md#联合与交叉类型
func TestOptionalPropertyAccess(t *testing.T) {
	const model = `export interface Options { label?: string; notify?: () => void }
export interface Other { label?: string }
export const defaults: Options = {}`
	const app = `import type {Options, Other} from "../model/options"
export function run(o: Options, either: Options | Other) {
  const first = o.label
  const second = o["label"]
  const callback = o.notify
  o.notify?.()
  o.label = "new"
  return [first, second, callback, either.label]
}
export function ensure(o: Options) { return o.label ??= "default" }
export function configure(p: Partial<Options>, text: import("remote-sdk").Text) {
  p.label = text
  p.notify = () => {}
}`
	const js = `import {defaults} from "../model/options"
export function title() { return defaults.label }`
	docs := []cg.Document{
		{Path: "model/options.ts", Content: []byte(model)},
		{Path: "app/use.ts", Content: []byte(app)},
		{Path: "app/title.js", Content: []byte(js)},
	}
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		g, _, err := cg.Analyze(t.Context(), "optional-access", docs, cg.Options{Level: level, Admission: cg.AnalysisAdmission()})
		if err != nil {
			t.Fatal(err)
		}
		type site struct {
			path       string
			at, target int
			kind       cg.RelationKind
		}
		label, other := strings.Index(model, "label"), strings.LastIndex(model, "label")
		want := map[site]string{
			{"app/use.ts", strings.Index(app, "label = text"), label, cg.Writes}:                       "label",
			{"app/use.ts", strings.Index(app, "notify ="), strings.Index(model, "notify"), cg.Writes}:  "notify",
			{"app/use.ts", strings.Index(app, `label = "new"`), label, cg.Writes}:                      "label",
			{"app/use.ts", strings.Index(app, "label"), label, cg.Reads}:                               "label",
			{"app/use.ts", strings.Index(app, `"label"`), label, cg.Reads}:                             "label",
			{"app/use.ts", strings.Index(app, "notify"), strings.Index(model, "notify"), cg.Reads}:     "notify",
			{"app/use.ts", strings.Index(app, "notify?.()"), strings.Index(model, "notify"), cg.Reads}: "notify",
			{"app/use.ts", strings.Index(app, "label]"), label, cg.Reads}:                              "label",
			{"app/use.ts", strings.Index(app, "label]"), other, cg.Reads}:                              "label",
			{"app/use.ts", strings.Index(app, "label ??="), label, cg.Reads}:                           "label",
			{"app/use.ts", strings.Index(app, "label ??="), label, cg.Writes}:                          "label",
			{"app/title.js", strings.Index(js, "label"), label, cg.Reads}:                              "label",
		}
		for _, edge := range g.Relations() {
			if edge.Kind != cg.Reads && edge.Kind != cg.Writes && edge.Kind != cg.Calls {
				continue
			}
			n, _ := g.Node(edge.Target)
			if n.Name != "label" && n.Name != "notify" {
				continue
			}
			if n.NameLocation == nil || n.NameLocation.Path != "model/options.ts" {
				t.Fatalf("%s unexpected target %+v", level, n)
			}
			at := site{edge.Location.Path, edge.Location.StartByte, n.NameLocation.StartByte, edge.Kind}
			if edge.Confidence != cg.Constrained || n.Name != want[at] {
				t.Fatalf("%s unexpected %s: %+v", level, n.QualifiedName, edge)
			}
			checkDependencyEvidence(t, g, edge.ID)
			delete(want, at)
		}
		if len(want) > 0 {
			t.Errorf("%s missing %v", level, want)
		}
	}
}

// +case=Rejected writes keep their source diagnostics. Neither a field
// spelling nor the declared type of the receiver is enough to bind them.
// +link=component://docs/frontend/typescript.md#联合与交叉类型
func TestOptionalWriteDiagnostics(t *testing.T) {
	const src = `class Entry { readonly immutable?: string; count?: number }
export function update(row: Entry, value: unknown) {
 row.immutable = "invalid"
 row.count = value
 row.count = "invalid"
 row.count = 7
 row.immutable ??= "invalid"
 row.count ??= value
 row.count ??= "invalid"
 row.immutable ||= "invalid"
 row.count &&= value
 row.count ||= "invalid"
}`
	g, report, err := cg.Analyze(t.Context(), "field-writes", []cg.Document{{Path: "use.ts", Content: []byte(src)}}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var gaps, writes []int
	for _, d := range report.Gaps() {
		if d.Code == "unresolved_reference" {
			gaps = append(gaps, d.Location.Line)
		}
	}
	for _, edge := range g.Relations() {
		if edge.Kind == cg.Writes {
			n, _ := g.Node(edge.Target)
			if n.QualifiedName != "Entry.count" || edge.Confidence != cg.Constrained {
				t.Fatalf("unexpected write %+v -> %+v", edge, n)
			}
			writes = append(writes, edge.Location.Line)
		}
	}
	if !slices.Equal(gaps, []int{3, 4, 5, 7, 8, 9, 10, 11, 12}) || !slices.Equal(writes, []int{6}) {
		t.Fatalf("writes %v, gaps %v: %+v", writes, gaps, report.Gaps())
	}
}

// +case=An optional field may have one source across assignments. A replacement
// property, an unchecked nullable operand or a later write breaks that proof.
// +link=component://docs/frontend/typescript.md#局部值的来源
func TestProjectedFieldReads(t *testing.T) {
	const model = `export interface Row { note?: string; notify?(): void }
export interface Other { notify?(): void }`
	const use = `import type { Row, Other } from "./model"
export function read(first: Row, other: Row, maybe: Row | undefined, change: boolean, alternate: Other) {
  let current = first
  if (change) current = other
  const note = current.note
  current.notify?.()

  let copy = first
  if (change) copy = { ...copy }
  copy.notify?.()

  let distinct = first
  if (change) distinct = alternate
  distinct.notify?.()

  let mixed = first
  if (change) mixed = { ...first, note: "replacement" }
  const conflict = mixed.note

  let unchecked
  unchecked = maybe
  const unsafe = unchecked.note
  const asserted = unchecked!.note
  if (!unchecked) return
  const guarded = unchecked.note

  let captured = first
  const later = () => captured.note
  captured = other
}`
	checkMemberReads(t, model, use, "note", map[string]string{
		"current.note":             "Row.note",
		"unchecked!.note":          "Row.note",
		"guarded = unchecked.note": "Row.note",
	}, cg.Constrained)
	checkMemberReads(t, model, use, "notify", map[string]string{
		"current.notify": "Row.notify",
		"copy.notify":    "Row.notify",
	}, cg.Constrained)
}

// +case=A cache miss can initialize the same required field. The
// replacement still needs a checked value on the miss path.
// +link=component://docs/frontend/typescript.md#局部值的来源
func TestCacheEntryFieldOrigins(t *testing.T) {
	const model = `export interface Group { entries: string[] }`
	const use = `import type { Group } from "./model"
export function store(cache: Map<string, Group>, key: string) {
  let group = cache.get(key)
  if (!group) {
    group = { entries: [] }
    cache.set(key, group)
  }
  return group.entries
}
export function unchecked(cache: Map<string, Group>, key: string, value: any) {
  let item = cache.get(key)
  if (!item) item = { entries: value }
  return item.entries
}`
	checkMemberReads(t, model, use, "entries", map[string]string{"group.entries": "Group.entries"}, cg.Constrained)
}

// +case=An explicit update can preserve a required or optional field.
// Copying a different object or assigning an unchecked value cannot.
// +link=component://docs/frontend/typescript.md#局部值的来源
func TestSpreadUpdateReads(t *testing.T) {
	const model = `export interface Entry { labels: string[]; note?: string }`
	const use = `import type { Entry } from "./model"
export async function read(load: () => Promise<Entry | undefined>, other: Entry, change: boolean, value: any) {
  let entry = await load()
  if (!entry) return
  if (change) entry = { ...entry, labels: ["new"], note: "updated" }
  const labels = entry.labels
  const note = entry.note

  let current = other
  if (change) current = { labels: ["fresh"] }
  const updated = current.labels

  let copy = await load()
  if (!copy) return
  if (change) copy = { ...other, labels: [] }
  const replaced = copy.labels

  let invalid = await load()
  if (!invalid) return
  if (change) invalid = { ...invalid, labels: 42 }
  const incompatible = invalid.labels

  let dynamic = await load()
  if (!dynamic) return
  if (change) dynamic = { ...dynamic, labels: value }
  const unchecked = dynamic.labels
}`
	checkMemberReads(t, model, use, "labels", map[string]string{
		"entry.labels":   "Entry.labels",
		"current.labels": "Entry.labels",
	}, cg.Constrained)
	checkMemberReads(t, model, use, "note", map[string]string{"entry.note": "Entry.note"}, cg.Constrained)
}

// +case=A spread, captured store or guarded assignment can preserve
// a field declaration independently of the current object identity.
// +link=component://docs/frontend/typescript.md#局部值的来源
func TestNestedFieldReads(t *testing.T) {
	const model = `export interface Row { label: string; save(): void }
export interface Box { row?: Row }
export function load(): Row | undefined { return undefined }`
	const use = `import { load, type Box, type Row } from "./model"
export async function copy(fetch: () => Promise<Box>) {
  const result = await fetch()
  const copy = { ...result, ready: true }
  return copy.row?.label
}
export function capture(input: Row) {
  const box: Box = {}
  const later = () => box.row?.label
  box.row = input
  return later
}
export function fill(input: Box, change: boolean) {
  if (change) input.row = load()
  if (input.row) return input.row.label
}
export function replace(first: Row, second: Row) {
  const box = { row: first }
  const later = () => box.row.save()
  box.row = second
  return later
}`
	checkMemberReads(t, model, use, "label", map[string]string{
		"copy.row?.label": "Row.label",
		"box.row?.label":  "Row.label",
		"input.row.label": "Row.label",
	}, cg.Constrained)
	checkMemberReads(t, model, use, "save", nil, cg.Constrained)
}
