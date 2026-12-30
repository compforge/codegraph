package semantics_test

import (
	"context"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=Type evidence follows imported declarations, with aliases and array elements bound at their defining sites.
func TestTypedMemberBinding(t *testing.T) {
	defs := `export interface Base { id: string }
export interface Leaf extends Base { title: string }
export interface List { items: Leaf[] }
export function get(): List { throw 0 }
`
	source := `import { get, List as Items } from "./lib"
interface Leaf { title: number }
interface Merged { first: number }
interface Merged { second: number }
type Box = { value: Leaf }
export function run(xs: Items, m: Merged, b: Box) {
    const first = xs.items[0]
    first.title = get().items[0].title
    return [first.id, m.second, b.value.title]
}
`
	g, report, err := cg.Analyze(context.Background(), "binding", []cg.Document{{Path: "app.ts", Content: []byte(source)}, {Path: "lib.ts", Content: []byte(defs)}}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := map[int]string{}
	for _, tc := range []struct {
		expr, path, name string
		kind             cg.RelationKind
		confidence       cg.Confidence
	}{
		{"xs.items", "lib.ts", "List.items", cg.Reads, cg.Exact},
		{"first.title", "lib.ts", "Leaf.title", cg.Writes, cg.Exact},
		{"get().items", "lib.ts", "List.items", cg.Reads, cg.Exact},
		{"get().items[0].title", "lib.ts", "Leaf.title", cg.Reads, cg.Exact},
		{"first.id", "lib.ts", "Base.id", cg.Reads, cg.Constrained},
		{"m.second", "app.ts", "Merged.second", cg.Reads, cg.Exact},
		{"b.value.title", "app.ts", "Leaf.title", cg.Reads, cg.Exact},
		{"b.value", "app.ts", "Box.value", cg.Reads, cg.Exact},
	} {
		at := strings.Index(source, tc.expr) + strings.LastIndex(tc.expr, ".") + 1
		want[at] = tc.expr
		for _, r := range g.Relations() {
			if r.Location.Path != "app.ts" || r.Location.StartByte != at || (r.Kind != cg.Reads && r.Kind != cg.Writes) {
				continue
			}
			target, _ := g.Node(r.Target)
			if want[at] == "" || target.Location.Path != tc.path || target.QualifiedName != tc.name || r.Kind != tc.kind || r.Confidence != tc.confidence || r.Evidence[0].Basis != "typed_member" {
				t.Errorf("%s got %s %s %s %s", tc.expr, target.Location.Path, target.QualifiedName, r.Kind, r.Confidence)
			}
			delete(want, at)
		}
	}
	if len(want) > 0 {
		t.Errorf("missing %v, diagnostics %+v", want, report.Gaps())
	}
}

func TestUnknownReceiversDoNotBorrowMembers(t *testing.T) {
	source := `interface Item { title: string }
type Choice = {title: string} | {other: number}
class Holder {static title: string}
function dynamic(x:any) {return x.title}
function shadow<Item>(x:Item) {return x.title}
function choice(x:Choice) {return x.title}
function instance(x:Holder) {return x.title}
function absent(x:Item) {return x.missing}
function cycle() {const x=y, y=x;return x.title}
`
	g, report, err := cg.Analyze(context.Background(), "binding", []cg.Document{{Path: "app.ts", Content: []byte(source)}}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	reasons := map[int]string{}
	for _, d := range report.Gaps() {
		if (d.Code == "unresolved_reference" || d.Code == "dynamic_reference") && (d.Message == "title" || d.Message == "missing") {
			reasons[d.Location.Line] = d.Reason
		}
	}
	for _, r := range g.Relations() {
		if r.Kind == cg.Reads || r.Kind == cg.Writes || r.Kind == cg.BindsTo {
			if n, _ := g.Node(r.Target); n.Name == "title" {
				t.Errorf("unproven member %+v", r)
			}
		}
	}
	for line := 4; line <= 9; line++ {
		reason := "receiver_type_unknown"
		if line == 4 {
			reason = "dynamic_receiver"
		} else if line == 6 || line == 7 || line == 8 {
			reason = "member_not_bound"
		}
		if reasons[line] != reason {
			t.Errorf("line %d: %v", line, reasons)
		}
	}
}

func TestTypeParameterPreservesValueNamespace(t *testing.T) {
	code := `function Item(){} function run<Item>(x:Item){Item()}`
	g, _, err := cg.Analyze(context.Background(), "generic", []cg.Document{{Path: "a.ts", Content: []byte(code)}}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	called := false
	for _, r := range g.Relations() {
		if r.Kind == cg.Calls && r.Confidence == cg.Exact {
			called = true
		}
		if r.Kind == cg.UsesType {
			t.Fatal("type parameter bound to function", r)
		}
	}
	if !called {
		t.Fatal("missing value binding")
	}
}

func TestLiteralKeysAndValueUses(t *testing.T) {
	for _, ext := range []string{"js", "ts", "tsx"} {
		source := `const color = "red"
export function value(){return {color: 1, [color]: 2, color}}`
		g, report, err := cg.Analyze(context.Background(), "key", []cg.Document{{Path: "a." + ext, Content: []byte(source)}}, cg.Options{})
		if err != nil {
			t.Fatal(err)
		}
		sites := map[int]bool{}
		for _, r := range g.Relations() {
			if r.Kind == cg.Reads {
				sites[r.Location.StartByte] = true
			}
		}
		if len(sites) != 2 || !sites[strings.Index(source, "[color")+1] || !sites[strings.LastIndex(source, "color")] {
			t.Error(ext, sites)
		}
		for _, d := range report.Gaps() {
			if d.Message == "color" {
				t.Error(d)
			}
		}
	}
}

func TestPythonRedirectedStorage(t *testing.T) {
	source := `total = 0
def outer():
    total = 1
    def add():
        global total
        total = total + 1
    def bump():
        nonlocal item
        item = item + 1
    item = 2
    return add, bump
`
	g, _, err := cg.Analyze(context.Background(), "scope", []cg.Document{{Path: "scope.py", Content: []byte(source)}}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	count := map[int]map[cg.RelationKind]int{6: {}, 9: {}}
	for _, r := range g.Relations() {
		line := r.Location.Line
		if count[line] == nil || (r.Kind != cg.Reads && r.Kind != cg.Writes && r.Kind != cg.Captures) {
			continue
		}
		n, _ := g.Node(r.Target)
		if line == 6 && n.QualifiedName != "total" || line == 9 && n.QualifiedName != "outer.item" {
			t.Fatal(line, n.QualifiedName)
		}
		count[line][r.Kind]++
	}
	for line, m := range count {
		if m[cg.Reads] != 1 || m[cg.Writes] != 1 || line == 6 && m[cg.Captures] != 0 || line == 9 && m[cg.Captures] != 2 {
			t.Fatal(count)
		}
	}
}

// +case=Promise and array layers are consumed in order, with contextual evidence limited to the correct parameter.
// +case=Only proven array receivers supply element types to callback parameters. Each selector preserves its weakest premise.
func TestContextualMemberFlow(t *testing.T) {
	defs := `export interface Item { label: string }
export interface Group { items: ReadonlyArray<Item>; meta: { entries: Item[] } }
export interface Store { fetch(): Promise<Group> }
export async function load(): Promise<readonly Group[]> { throw 0 }
`
	for _, ext := range []string{"ts", "tsx"} {
		t.Run(ext, func(t *testing.T) {
			for _, tc := range []struct {
				expr       string
				count      int
				confidence cg.Confidence
			}{
				{"(await load())[0].items[0].label", 1, cg.Exact},
				{"groups[0].meta.entries[0].label", 1, cg.Exact},
				{"groups.map(g => g.meta.entries[0].label)", 1, cg.Constrained},
				{"(await store.fetch()).items[0].label", 1, cg.Constrained},
				{"(await pending[0]).label", 1, cg.Exact},
				{"(await load()).map(g => g.items[0].label)", 1, cg.Constrained},
				{"groups.filter(g => true).flatMap(g => g.items.map(i => i.label))", 1, cg.Constrained},
				{"groups.find(g => true)?.items.at(0)?.label", 1, cg.Constrained},
				{"items.sort((a,b) => a.label.localeCompare(b.label))", 2, cg.Constrained},
				{"items.reduce((acc,item) => acc + item.label, '')", 1, cg.Constrained},
				{"items.map(function(item){return item.label})", 1, cg.Constrained},
				{"items.map(item => { const alias = item; return alias.label })", 1, cg.Constrained},
				{"items.map((item,index) => index.label)", 0, ""},
				{"items.map((item:any) => item.label)", 0, ""},
				{"items.map(item => { const f=(item:any)=>item.label; return f })", 0, ""},
				{"items.map(item => item.label).map(s => s.label)", 1, cg.Constrained},
				{"items.reduce((acc,item) => acc.label, {})", 0, ""},
				{"pending[0].label", 0, ""},
				{"load()[0].items[0].label", 0, ""},
				{"opaque.map(item => item.label)", 0, ""},
			} {
				t.Run(tc.expr, func(t *testing.T) {
					src := `import { Item, Group, Store, load } from "./lib"
async function f(items: Array<Item>, groups: Group[], store: Store, pending: Promise<Item>[], opaque:any) {
    return ` + tc.expr + `
}`
					g, report, err := cg.Analyze(t.Context(), "flow", []cg.Document{{Path: "lib.ts", Content: []byte(defs)}, {Path: "app." + ext, Content: []byte(src)}}, cg.Options{})
					if err != nil {
						t.Fatal(err)
					}
					count := 0
					for _, r := range g.Relations() {
						if r.Kind != cg.Reads {
							continue
						}
						n, _ := g.Node(r.Target)
						if n.Name != "label" {
							continue
						}
						count++
						if n.QualifiedName != "Item.label" || n.Location.Path != "lib.ts" || r.Confidence != tc.confidence {
							t.Errorf("%s %s", n.QualifiedName, r.Confidence)
						}
					}
					if count != tc.count {
						t.Errorf("label targets %d want %d, diagnostics %+v", count, tc.count, report.Gaps())
					}
				})
			}
		})
	}
}

func TestShadowedContainerAndUnsupportedAnnotations(t *testing.T) {
	src := `interface Item { label:string }
interface FactoryBase { create(): Item }
interface SpecialItem extends Item { label: "custom" }
interface CustomFactory extends FactoryBase { create: () => SpecialItem }
function shadowed(f: CustomFactory) { return f.create().label }
class Factory { static create(): Item { throw 0 } }
function wrongReceiver(f:Factory) { return f.create().label }
interface Promise<T> { other:T }
interface Array<T> { map(fn:unknown): void }
async function f(p:Promise<Item>, a:Array<Item>, x:Item) {
    const y: unknown = x
    a.map(item => item.label)
    return [(await p).label, y.label]
}
function g<Array>(xs:Array){ xs.map(x=>x.label) }
`
	g, _, err := cg.Analyze(t.Context(), "shadow", []cg.Document{{Path: "a.ts", Content: []byte(src)}}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	// The function property shadows the inherited method. Its return
	// signature identifies SpecialItem without proving a dispatch target.
	at := strings.Index(src, "f.create().label") + len("f.create().")
	found := false
	for _, r := range g.Relations() {
		n, _ := g.Node(r.Target)
		if r.Kind == cg.Calls && n.Name == "create" {
			t.Errorf("unproven call %+v", r)
		}
		if (r.Kind == cg.Reads || r.Kind == cg.BindsTo) && n.Name == "label" {
			if r.Location.StartByte != at || n.QualifiedName != "SpecialItem.label" {
				t.Errorf("unproven target %s %+v", n.QualifiedName, r)
			}
			found = found || r.Kind == cg.Reads
		}
	}
	if !found {
		t.Fatal("missing property result read")
	}
}

// +case=A merged interface checks all direct members before walking any inherited members.
func TestMergedInterfaceOverridesBaseAcrossDeclarations(t *testing.T) {
	for _, decls := range []string{
		"interface Item extends Base {}\ninterface Item { title: 'new' }",
		"interface Item { title: 'new' }\ninterface Item extends Base {}",
	} {
		src := "interface Base { title:string; id:string }\n" + decls + "\nfunction f(v:Item){return [v.title,v.id]}"
		graph, _, err := cg.Analyze(t.Context(), "merged", []cg.Document{{Path: "item.ts", Content: []byte(src)}}, cg.Options{})
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]cg.Confidence{"Item.title": cg.Exact, "Base.id": cg.Constrained}
		for _, edge := range graph.Relations() {
			if edge.Kind != cg.Reads {
				continue
			}
			target, _ := graph.Node(edge.Target)
			if target.Name != "title" && target.Name != "id" {
				continue
			}
			if want[target.QualifiedName] != edge.Confidence {
				t.Errorf("unexpected %s %s", target.QualifiedName, edge.Confidence)
			}
			delete(want, target.QualifiedName)
		}
		if len(want) != 0 {
			t.Errorf("missing members: %v", want)
		}
	}
}

// +case=An imported array alias, loop binding and nested patterns retain the external member's declaration site.
func TestTypedBindingSites(t *testing.T) {
	defs := `export interface Entry { label: string }
export interface Row { entry: Entry }
export type Rows = ReadonlyArray<Row>
export type Batch = Rows`
	source := `import { Batch, Entry, Row } from "./model"
interface Other { label: number }
function render(rows: Batch, a: {item:Entry}, b: {item:Other}) {
 for (const row of rows) {
   const {entry: local} = row
   local.label
 }
 for (const {entry} of rows) entry.label
 const [{entry: first}] = rows
 return [first.label, a.item.label, b.item.label]
}
function read({entry: selected}: Row) { return selected.label }
function nested(rows: Batch) { return rows.map(({entry: value})=>value.label) }
function unsupported(rows: Batch, x: Row, alternate:Other) {
 for (const key in rows) key.label
 const {entry: maybe = alternate} = x
 return maybe.label
}
type A=B[]
type B=A
function cycle(x:A){return x[0].label}
`
	for _, ext := range []string{".ts", ".tsx"} {
		g, report, err := cg.Analyze(context.Background(), "binding", []cg.Document{{Path: "use" + ext, Content: []byte(source)}, {Path: "model.ts", Content: []byte(defs)}}, cg.Options{})
		if err != nil {
			t.Fatal(err)
		}
		expected := map[int]string{}
		for _, name := range []string{"local", "entry", "first", "a.item", "b.item", "selected", "value"} {
			expected[strings.Index(source, name+".label")+len(name)+1] = name
		}
		for _, r := range g.Relations() {
			if r.Kind != cg.Reads {
				continue
			}
			n, _ := g.Node(r.Target)
			if n.Name != "label" {
				continue
			}
			at := r.Location.StartByte
			expr := expected[at]
			want := "Entry.label"
			if expr == "b.item" {
				want = "Other.label"
			}
			confidence := cg.Exact
			if expr == "local" || expr == "entry" || expr == "value" {
				confidence = cg.Constrained
			}
			if expr == "" || n.QualifiedName != want || r.Confidence != confidence {
				t.Errorf("%s %s at %d: %s %s", ext, expr, at, n.QualifiedName, r.Confidence)
			}
			delete(expected, at)
		}
		if len(expected) > 0 {
			t.Errorf("%s missing %v, diagnostics %+v", ext, expected, report.Gaps())
		}
	}
}

// +case=Selectors on an array element, a type alias or a callback parameter resolve to the same external declaration.
func TestTypedMethodDependencies(t *testing.T) {
	defs := `export class Row { label=""; save() {} }
export type Rows = ReadonlyArray<Row>
export interface Input { row: Row }
export function load(): Row { throw 0 }
`
	src := `import { Rows, Input, load } from "./model"
class Other { save(){}; absent(){} }
export function render(rows: Rows, input: Input) {
 for(const r of rows){ r.save(); r.label }
 const {row} = input
 const {row: alias} = input
 row.save()
 alias.save()
 rows.forEach(item => item.save())
 load().save()
 row.absent()
}
`
	for _, ext := range []string{".ts", ".tsx"} {
		g, report, err := cg.Analyze(context.Background(), "members", []cg.Document{{Path: "model.ts", Content: []byte(defs)}, {Path: "use" + ext, Content: []byte(src)}}, cg.Options{Admission: cg.AnalysisAdmission()})
		if err != nil {
			t.Fatal(err)
		}
		want := map[int]string{}
		for _, expr := range []string{"r.save()", "row.save()", "alias.save()", "item.save()", "load().save()"} {
			want[strings.Index(src, expr)] = "Row.save"
		}
		for _, pattern := range []string{"{row}", "{row:"} {
			want[strings.Index(src, pattern)+1] = "Input.row"
		}
		want[strings.Index(src, "r.label")+2] = "Row.label"
		for _, r := range g.Relations() {
			if r.Location.Path != "use"+ext || (r.Kind != cg.Calls && r.Kind != cg.Reads) {
				continue
			}
			target, _ := g.Node(r.Target)
			if target.Kind != cg.Method && target.Kind != cg.Property && target.Kind != cg.Field {
				continue
			}
			site := r.Location.StartByte
			if want[site] != target.QualifiedName || target.Location.Path != "model.ts" || (target.Kind == cg.Method && (r.Kind != cg.Calls || r.Confidence != cg.Constrained)) {
				t.Errorf("%s unexpected %v to %s at %d", ext, r.Kind, target.QualifiedName, site)
			}
			delete(want, site)
		}
		if len(want) > 0 {
			t.Errorf("%s missing %v; gaps %+v", ext, want, report.Gaps())
		}
		for _, d := range report.Gaps() {
			if d.Message == "save" {
				t.Errorf("resolved selector still reported: %+v", d)
			}
		}
	}
}

// +case=Inline callbacks retain visible calls, shadows block imports and returning a function does not execute its body.
func TestCallbackDependencyOwnership(t *testing.T) {
	for _, ext := range []string{".ts", ".js"} {
		src := `import {work} from "./lib"
test("top",()=>work())
test("shadow",work=>work())
function run(){ queue(function(){work()}) }
function deferred(){return ()=>work()}
function build(){const saved=work(); const inner=()=>saved;return inner()}
const handle=()=>work()
`
		g, _, err := cg.Analyze(context.Background(), "callbacks", []cg.Document{{Path: "app" + ext, Content: []byte(src)}, {Path: "lib" + ext, Content: []byte("export function work(){return 1}")}}, cg.Options{Admission: cg.AnalysisAdmission()})
		if err != nil {
			t.Fatal(err)
		}
		owners := map[string]bool{"": true, "run": true, "build.saved": true, "handle": true, "deferred.=>": true}
		for _, r := range g.Relations() {
			if r.Kind != cg.Calls {
				continue
			}
			target, _ := g.Node(r.Target)
			if target.Name != "work" {
				continue
			}
			caller, _ := g.Node(r.Source)
			if !owners[caller.QualifiedName] {
				t.Errorf("%s unexpected caller %+v", ext, caller)
			}
			delete(owners, caller.QualifiedName)
		}
		if len(owners) > 0 {
			t.Errorf("%s missing callers %v", ext, owners)
		}
		inner := g.Find("app"+ext, cg.Variable, "build.inner")
		if len(inner) != 1 || len(g.RelationsFrom(inner[0].ID, cg.Captures)) != 1 || len(g.RelationsTo(inner[0].ID, cg.Calls)) != 1 {
			t.Errorf("%s lost inner callable or its captured value", ext)
		}
	}
}

// +case=An object callback borrows its parameter type from a unique interface member. Type arguments belong to the annotation's scope.
func TestCallbackMemberDependencies(t *testing.T) {
	lib := `export class Store { save(){} }
 export interface Context { store: Store }
 export interface Task<T> { run(this:void,arg:T): void; stop: (arg:T) => void }
 export interface Options<T> { start(ctx:Context,arg:T): void }
 export function define<T>(opts:Options<T>){return opts}
 export interface Ambiguous { start(arg:Context):void; start(arg:Store):void }
 export interface Generic { start<Context>(arg:Context):void }
 export class Service { get store():Store {throw 0}; method():Store {throw 0} }`
	src := `import {Context as C,Task,define,Ambiguous,Generic,Service} from "./lib"
 interface Context { store: number }
 export function task():Task<C>{
   return { run: async (ctx)=>ctx.store.save(), stop: item=>item.store.save() }
 }
 export async function later():Promise<Task<C>>{
   return { run: rowAsync=>rowAsync.store.save(), stop:()=>{} }
 }
 export function invalid():Promise<Task<C>>{
   return { run: rowSync=>rowSync.store.save(), stop:()=>{} }
 }
 define<string>({start: (c,arg)=>c.store.save()})
 const alias = define
 alias<string>({start: (row,arg)=>row.store.save()})
 export function explicit():Task<C>{return {run:(y:Context)=>y.store.save(),stop:()=>{}}}
 export function multi():Ambiguous{return {start:z=>z.store.save()}}
 export function shadow():Generic{return {start:a=>a.store.save()}}
 export function read(s:Service){s.store.save(); s.method.save(); s.store()}`
	g, _, err := cg.Analyze(context.Background(), "callbacks", []cg.Document{{Path: "app.ts", Content: []byte(src)}, {Path: "lib.ts", Content: []byte(lib)}}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := map[int]cg.RelationKind{
		strings.Index(src, "rowAsync.store.save"):        cg.Calls,
		strings.Index(src, "ctx.store.save"):             cg.Calls,
		strings.Index(src, "item.store.save"):            cg.Calls,
		strings.Index(src, "=>c.store.save") + len("=>"): cg.Calls,
		strings.Index(src, "row.store.save"):             cg.Calls,
		strings.Index(src, "s.store.save"):               cg.Calls,
		strings.Index(src, "s.store.save") + len("s."):   cg.Reads,
		strings.Index(src, "s.store()") + len("s."):      cg.Reads,
	}
	for _, r := range g.Relations() {
		if r.Location.Path != "app.ts" || r.Kind != cg.Reads && r.Kind != cg.Calls {
			continue
		}
		n, _ := g.Node(r.Target)
		if n.QualifiedName != "Store.save" && n.QualifiedName != "Service.store" {
			continue
		}
		at := r.Location.StartByte
		if n.QualifiedName == "Store.save" && at != strings.Index(src, "s.store.save") {
			if owner, _ := g.Node(r.Source); owner.Kind != cg.Property {
				t.Errorf("call at %d attributed to %s", at, owner.QualifiedName)
			}
		}
		if r.Confidence != cg.Constrained || want[at] != r.Kind || n.Location.Path != "lib.ts" {
			t.Errorf("unexpected %s %s at %d (%s)", r.Kind, n.QualifiedName, at, r.Confidence)
		}
		delete(want, at)
	}
	if len(want) != 0 {
		t.Errorf("missing dependencies: %v", want)
	}
}

// +case=A readonly field and a const resolve their constructors at the initializer, across module and re-export boundaries.
func TestConstructorValueFlow(t *testing.T) {
	const source = `import { Session } from "./session"
import * as api from "../model"
class Store { list() {} }
export function read(s: Session) {
    const local = new api.Store()
    const alias = local
    s.store.list()
    alias.list()
    return [s.store.size, local.size]
}`
	for _, ext := range []string{".ts", ".tsx"} {
		t.Run(ext, func(t *testing.T) {
			g, report, err := cg.Analyze(t.Context(), "constructors", []cg.Document{
				{Path: "model/index.ts", Content: []byte(`export { Store } from "./store"`)},
				{Path: "model/store.ts", Content: []byte(`export class Store { size = 0; list() {} }`)},
				{Path: "app/session.ts", Content: []byte(`import {Store as Cache} from "../model"
export class Session { public readonly store = (new Cache()) }`)},
				{Path: "app/use" + ext, Content: []byte(source)},
			}, cg.Options{Admission: cg.AnalysisAdmission()})
			if err != nil {
				t.Fatal(err)
			}
			want := map[int]string{
				strings.Index(source, "s.store.list()"): "Store.list",
				strings.Index(source, "alias.list()"):   "Store.list",
				strings.Index(source, "size"):           "Store.size",
				strings.LastIndex(source, "size"):       "Store.size",
			}
			for _, r := range g.Relations() {
				if r.Location.Path != "app/use"+ext || r.Kind != cg.Calls && r.Kind != cg.Reads {
					continue
				}
				n, _ := g.Node(r.Target)
				if n.Name != "list" && n.Name != "size" {
					continue
				}
				at := r.Location.StartByte
				if n.Location.Path != "model/store.ts" || n.QualifiedName != want[at] || r.Confidence != cg.Constrained || (r.Kind == cg.Calls) != (n.Name == "list") {
					t.Errorf("unexpected %s -> %s at %d (%s)", r.Kind, n.QualifiedName, at, r.Confidence)
				}
				delete(want, at)
			}
			if len(want) != 0 {
				t.Fatalf("missing %v, diagnostics %+v", want, report.Gaps())
			}
			rows := query(t, g, "MATCH (:Document {path:'app/use"+ext+"'})-[:depends_on]->(:Document {path:'model/store.ts'}) RETURN 1 AS hit", nil)
			if len(rows) != 1 {
				t.Fatal(rows)
			}
		})
	}
}

// +case=Only resets to the same class preserve an inferred private field
// receiver. A structural match or unknown store cannot justify dispatch.
// +link=component://docs/frontend/typescript.md#编译器提供的接收者类型
func TestPrivateFieldReceivers(t *testing.T) {
	const model = `export class A { save() {} }
export class B { save() {} }`
	const head = `import { A, B } from "../model/items"
class Session {
  private store = new A()
  #cache = new A()
  reset(key: string, input: any) { `
	a := []string{"A.save"}
	for _, tc := range []struct {
		name, write, read string
		want              []string
	}{
		{"same class", "this.store = new A()", "this.store", a},
		{"same private name", "this.#cache = new A()", "this.#cache", a},
		{"structural match", "this.store = new B()", "this.store", nil},
		{"private replacement", "this.#cache = new B()", "this.#cache", nil},
		{"unknown", "this.store = input", "this.store", nil},
		{"alias", "const other = this; other.store = input", "this.store", nil},
		{"computed", "this[key] = input", "this.store", nil},
		{"computed alias", "const other = this; other[key] = input", "this.store", nil},
		{"string key", "this['store'] = input", "this.store", nil},
		{"erased receiver", "(this as any).store = input", "this.store", nil},
		{"unrelated class", "class Other { private store = new B(); set() { this.store = input } }", "this.store", a},
		{"constructor assertion", "this.store = new (input as typeof A)()", "this.store", nil},
		{"delete", "delete this.store", "this.store", nil},
		{"private slot", "this[key] = input", "this.#cache", a},
		{"unrelated write", "this.store = input", "this.#cache", a},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkModelCalls(t, model, "", head+tc.write+" } read() { "+tc.read+".save() } }", tc.want)
		})
	}
}

// +case=An initializer cannot override an explicit type or prove a public mutable field, shadowed constructor or computed target.
func TestConstructorValueBoundaries(t *testing.T) {
	const source = `import { Store } from "./store"
interface View { size: number }
class Unrelated { list() {} }
class Session {
    mutable = new Store()
    static readonly shared = new Store()
    readonly declared: View = new Store()
    readonly opaque: unknown = new Store()
}
function read(s: Session, table: any, key: string) {
    const opaque: unknown = new Store()
    opaque.list()
    const dynamic = new table[key]()
    dynamic.list()
    const {part} = new Store()
    part.list()
    return [s.mutable.size, s.shared.size, s.declared.size, s.opaque.size, opaque.size, dynamic.size]
}
function shadow(Store: any) {
    const other = (new Store())
    other.list()
    return other.size
}`
	g, _, err := cg.Analyze(t.Context(), "boundaries", []cg.Document{
		{Path: "app.ts", Content: []byte(source)},
		{Path: "store.ts", Content: []byte(`export class Store { size = 0; part: any; list() {} }`)},
	}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	hits := 0
	for _, r := range g.Relations() {
		if r.Location.Path != "app.ts" || r.Kind != cg.Reads && r.Kind != cg.Calls {
			continue
		}
		n, _ := g.Node(r.Target)
		if n.Name != "size" && n.Name != "list" {
			continue
		}
		if n.QualifiedName != "View.size" || r.Location.StartByte != strings.Index(source, "s.declared.size")+len("s.declared.") {
			t.Errorf("unexpected %s -> %s at %d", r.Kind, n.QualifiedName, r.Location.StartByte)
		}
		hits++
	}
	if hits != 1 {
		t.Fatalf("got %d member targets, want only the explicit View.size", hits)
	}
}

// +case=The nullable receiver weakens member evidence across aliases, calls and containers without weakening the declaration itself.
func TestNullableMemberBinding(t *testing.T) {
	const model = `export interface Item { label: string }
export class Catalog { item: Item; find() {} }
export type Maybe = null | (Catalog | undefined)
export function current(): Catalog | undefined { throw 0 }
export function load(): Promise<(Item | null)[]> { throw 0 }`
	const use = `import { current, load, Maybe, Item, Catalog } from "../model"
export async function read(m: Maybe, c: Catalog | null, i: undefined | /* absent */ Item, plain: Item) {
    const active = current()
    if (active) active.find()
    if (c) c.item.label
    return [m?.item.label, i?.label, (await load())[0]?.label, plain.label]
}`
	for _, ext := range []string{".ts", ".tsx"} {
		t.Run(ext, func(t *testing.T) {
			path := "app/use" + ext
			g, report, err := cg.Analyze(t.Context(), "nullable", []cg.Document{
				{Path: "model.ts", Content: []byte(model)},
				{Path: path, Content: []byte(use)},
			}, cg.Options{Admission: cg.AnalysisAdmission()})
			if err != nil {
				t.Fatal(err)
			}
			want := map[int]cg.Confidence{strings.Index(use, "active.find()"): cg.Constrained}
			for _, expr := range []string{"c.item.label", "m?.item.label", "i?.label", "(await load())[0]?.label", "plain.label"} {
				at := strings.Index(use, expr) + len(expr) - len("label")
				want[at] = cg.Constrained
				if expr == "plain.label" {
					want[at] = cg.Exact
				}
			}
			for _, r := range g.Relations() {
				if r.Location.Path != path || r.Kind != cg.Reads && r.Kind != cg.Calls {
					continue
				}
				n, _ := g.Node(r.Target)
				if n.Name != "label" && n.Name != "find" {
					continue
				}
				at := r.Location.StartByte
				if n.Location.Path != "model.ts" || want[at] != r.Confidence || (r.Kind == cg.Calls) != (n.Name == "find") {
					t.Errorf("unexpected %s -> %s at %d (%s)", r.Kind, n.QualifiedName, at, r.Confidence)
				}
				delete(want, at)
			}
			if len(want) != 0 {
				t.Fatalf("missing %v, diagnostics %+v", want, report.Gaps())
			}
		})
	}
}

// +case=Unsupported or unbound alternatives still count as alternatives. A string literal is not a nullish type.
func TestNullableMemberBoundaries(t *testing.T) {
	const source = `interface A { label: string }
interface B { other: string }
function read(a: A | B | null, b: A | Missing | undefined, c: "null" | A, d: A | void, e: null | undefined) {
    return [a?.label, b?.label, c.label, d?.label, e?.label]
}`
	g, report, err := cg.Analyze(t.Context(), "unions", []cg.Document{{Path: "app.ts", Content: []byte(source)}}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range g.Relations() {
		if r.Kind == cg.Reads || r.Kind == cg.BindsTo {
			if n, _ := g.Node(r.Target); n.Name == "label" {
				t.Errorf("unproven target %+v", r)
			}
		}
	}
	reasons := map[string]int{}
	for _, d := range report.Gaps() {
		if d.Message == "label" {
			reasons[d.Reason]++
		}
	}
	// Both A | B and "null" | A have known alternatives without a shared label.
	if reasons["member_not_bound"] != 2 || reasons["receiver_type_unknown"] != 3 {
		t.Fatalf("expected two missing shared members and three unknown receivers, got %+v", report.Gaps())
	}
}

// +case=The optional access operator belongs to the selector, not the receiver spelling used for binding.
func TestOptionalCallReceiver(t *testing.T) {
	const source = `function run(client: Client | null) {
    client?.send()
    return () => client?.send()
}`
	b, err := cg.NewBatch("optional", cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	facts, err := b.Extract(t.Context(), cg.Document{Path: "app.ts", Content: []byte(source)})
	if err != nil {
		t.Fatal(err)
	}
	if len(facts.Calls) != 2 {
		t.Fatal(facts.Calls)
	}
	for _, call := range facts.Calls {
		if call.Name != "send" || call.Receiver != "client" {
			t.Errorf("unexpected callee %q on %q", call.Name, call.Receiver)
		}
	}
}

// +case=Both catalogs identify find. Only the populated array supplies
// Row through T[number]. The empty array cannot borrow a declaration named T.
// +link=component://docs/compiler/analysis.md#类型求值
func TestGenericReceiverBinding(t *testing.T) {
	const model = `interface T { hidden: string }
export interface Meta { title: string }
export interface Page<K, V> { key: K; meta: Meta; value: V }
export class Catalog<T> { find(): T { throw 0 } }
export function open<T extends readonly unknown[]>(items: T): Catalog<T[number]> { throw 0 }`
	const use = `import { open, Page } from "./model"
import * as lib from "./model"
interface Row { hidden: string }
type Alias<T> = Page<string, T>
export async function read(page: Page<string, Row>, pages: Promise<lib.Page<string, Row>[]>, row: Row, alias: Alias<Row>) {
    const catalog = open([row])
    const empty = open([])
    empty.find().hidden
    page.key = "key"
    const first = (await pages)[0]
    return [catalog.find().hidden, page.value.hidden, page.meta.title, first.meta.title, alias.meta]
}`
	for _, ext := range []string{".ts", ".tsx"} {
		t.Run(ext, func(t *testing.T) {
			path := "use" + ext
			g, report, err := cg.Analyze(t.Context(), "generic", []cg.Document{
				{Path: "model.ts", Content: []byte(model)},
				{Path: path, Content: []byte(use)},
			}, cg.Options{Admission: cg.AnalysisAdmission()})
			if err != nil {
				t.Fatal(err)
			}
			want := map[int]struct {
				name string
				kind cg.RelationKind
			}{
				strings.Index(use, "catalog.find"):                                   {"Catalog.find", cg.Calls},
				strings.Index(use, "empty.find"):                                     {"Catalog.find", cg.Calls},
				strings.Index(use, "catalog.find().hidden") + len("catalog.find()."): {"Row.hidden", cg.Reads},
				strings.Index(use, "key ="):                                          {"Page.key", cg.Writes},
				strings.Index(use, "value.hidden"):                                   {"Page.value", cg.Reads},
				strings.LastIndex(use, "hidden"):                                     {"Row.hidden", cg.Reads},
				strings.Index(use, "page.meta") + len("page."):                       {"Page.meta", cg.Reads},
				strings.Index(use, "alias.meta") + len("alias."):                     {"Page.meta", cg.Reads},
				strings.Index(use, "first.meta") + len("first."):                     {"Page.meta", cg.Reads},
				strings.Index(use, "title"):                                          {"Meta.title", cg.Reads},
				strings.LastIndex(use, "title"):                                      {"Meta.title", cg.Reads},
			}
			for _, r := range g.Relations() {
				if r.Location.Path != path || r.Kind != cg.Reads && r.Kind != cg.Writes && r.Kind != cg.Calls {
					continue
				}
				n, _ := g.Node(r.Target)
				switch n.Name {
				case "find", "key", "value", "meta", "title", "hidden":
				default:
					continue
				}
				at := r.Location.StartByte
				expected := want[at]
				targetPath := "model.ts"
				if expected.name == "Row.hidden" {
					targetPath = path
				}
				if n.Location.Path != targetPath || n.QualifiedName != expected.name || r.Kind != expected.kind || r.Confidence != cg.Constrained {
					t.Errorf("unexpected %s %s at %d (%s), want %+v", r.Kind, n.QualifiedName, at, r.Confidence, expected)
				}
				delete(want, at)
			}
			if len(want) != 0 {
				t.Fatalf("missing %v, diagnostics %+v", want, report.Gaps())
			}
		})
	}
}

// +case=An object method and an arrow use the same interface contract. Resolve alias arguments at their written site and keep each callable's dependency ownership.
func TestContextualObjectMethods(t *testing.T) {
	const api = `export interface Task<K, T> { run: (this: void, item: T, key: K) => void }
export class Store { save() {} }
export interface Row { store: Store }`
	const aliases = `import { Task, Row as Entry } from "./api"
type Job = Task<string, Entry>
export type JobAlias = Job
export type OptionalJob = Task<string, Entry> | undefined
export function register(job: JobAlias) {}`
	const use = `import { Task, Row } from "./api"
import { JobAlias, OptionalJob, register } from "./jobs"
interface Entry { store: number }
const first: Task<string, Row> = { async run(a) { a.store.save() } }
const second: JobAlias = { run: b => b.store.save() }
function build(): JobAlias { return { run(this: void, c) { c.store.save() } } }
const optional: OptionalJob = { run(e) { e.store.save() } }
register({ run(d) { d.store.save() } })`
	for _, ext := range []string{".ts", ".tsx"} {
		t.Run(ext, func(t *testing.T) {
			path := "use" + ext
			g, report, err := cg.Analyze(t.Context(), "tasks", []cg.Document{
				{Path: "api.ts", Content: []byte(api)},
				{Path: "jobs.ts", Content: []byte(aliases)},
				{Path: path, Content: []byte(use)},
			}, cg.Options{Admission: cg.AnalysisAdmission()})
			if err != nil {
				t.Fatal(err)
			}
			want := map[int]cg.RelationKind{
				strings.Index(use, "a.store.save"): cg.Calls,
				strings.Index(use, "b.store.save"): cg.Calls,
				strings.Index(use, "c.store.save"): cg.Calls,
				strings.Index(use, "e.store.save"): cg.Calls,
				strings.Index(use, "d.store.save"): cg.Calls,
			}
			for _, r := range g.Relations() {
				if r.Location.Path != path || r.Kind != cg.Reads && r.Kind != cg.Calls {
					continue
				}
				n, _ := g.Node(r.Target)
				if n.Name != "save" {
					continue
				}
				at := r.Location.StartByte
				if n.Location.Path != "api.ts" || n.QualifiedName != "Store.save" || want[at] != r.Kind || r.Confidence != cg.Constrained {
					t.Errorf("unexpected %s to %s at %d (%s)", r.Kind, n.QualifiedName, at, r.Confidence)
				}
				delete(want, at)
			}
			if len(want) != 0 {
				t.Fatalf("missing %v, diagnostics %+v", want, report.Gaps())
			}
		})
	}
}

// +case=Explicit types, type parameters, accessors and ambiguous contracts do not supply an implicit callback parameter.
func TestContextualObjectMethodBoundaries(t *testing.T) {
	const src = `interface Row { title: string }
interface Task<T> { run(row: T): void }
interface Choice { run(row: Row): void; run(row: string): void }
type Concrete = Task<Row>
type Generic<T> = Task<T>
type A = B
type B = A
const explicit: Concrete = { run(x: unknown) { x.title } }
const generic: Concrete = { run<T>(x) { x.title } }
const setter: Concrete = { set run(x) { x.title } }
const computed: Concrete = { ["run"](x) { x.title } }
const overload: Choice = { run(x) { x.title } }
const unresolved: Generic<unknown> = { run(x) { x.title } }
const cycle: A = { run(x) { x.title } }`
	g, _, err := cg.Analyze(t.Context(), "boundaries", []cg.Document{{Path: "use.ts", Content: []byte(src)}}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range g.Relations() {
		if r.Kind == cg.Reads || r.Kind == cg.BindsTo {
			if n, _ := g.Node(r.Target); n.Name == "title" {
				t.Errorf("unexpected contextual binding at line %d", r.Location.Line)
			}
		}
	}
}

// +case=A static factory supplies its declared result across imports, aliases and await. Instance methods on the result use the same type proof.
func TestStaticMethodBinding(t *testing.T) {
	const model = `export class Session { ready = true; save() {} }
export class Factory {
    static async open<T>(arg: T): Promise<Session> { throw 0 }
    static current(): Session { throw 0 }
    static active: Session
    current(): number { return 0 }
}`
	const use = `import { Source as Maker } from "./index"
import * as api from "./model"
import type { Factory as Contract } from "./model"
class Session { save() {} }
class Local extends Maker {}
export async function run(instance: Contract) {
    const Alias = Maker
    const item = await Maker.open(1)
    item.save()
    Alias.current().save()
    Alias.active.save()
    api.Factory.current().save()
    Local.current().save()
    instance.current()
    return item.ready
}`
	for _, ext := range []string{".ts", ".tsx"} {
		t.Run(ext, func(t *testing.T) {
			path := "use" + ext
			g, report, err := cg.Analyze(t.Context(), "static", []cg.Document{
				{Path: "model.ts", Content: []byte(model)},
				{Path: "index.ts", Content: []byte(`export { Factory as Source } from "./model"`)},
				{Path: path, Content: []byte(use)},
			}, cg.Options{Admission: cg.AnalysisAdmission()})
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]int{
				"Maker.open(1)":       strings.Index(model, "open<T>"),
				"instance.current()":  strings.Index(model, "current(): number"),
				"ready":               strings.Index(model, "ready ="),
				"active":              strings.Index(model, "active: Session"),
				"Alias.active.save()": strings.Index(model, "save()"),
				"item.save()":         strings.Index(model, "save()"),
			}
			for _, recv := range []string{"Alias", "api.Factory", "Local"} {
				want[recv+".current()"] = strings.Index(model, "current(): Session")
				want[recv+".current().save()"] = strings.Index(model, "save()")
			}
			for _, r := range g.Relations() {
				if r.Location.Path != path || r.Kind != cg.Calls && r.Kind != cg.Reads {
					continue
				}
				n, _ := g.Node(r.Target)
				if n.Kind != cg.Method && n.Kind != cg.Field {
					continue
				}
				expr := use[r.Location.StartByte:r.Location.EndByte]
				at, ok := want[expr]
				if !ok || n.Location.Path != "model.ts" || n.NameLocation.StartByte != at || r.Confidence != cg.Constrained {
					t.Errorf("unexpected %s %s -> %s at %+v (%s)", r.Kind, expr, n.QualifiedName, n.NameLocation, r.Confidence)
				}
				delete(want, expr)
			}
			if len(want) != 0 {
				t.Fatalf("missing %v, diagnostics %+v", want, report.Gaps())
			}
		})
	}
}

// +case=Class values and instances have separate members. Shadowing and type-only imports cannot establish a static factory.
func TestStaticMethodBoundaries(t *testing.T) {
	const use = `import { Factory } from "./model"
import type { Factory as TypeOnly } from "./model"
import { Hidden, LocalType } from "./types"
class Local { static build() {} work() {} }
function check(obj: Factory, local: Local) {
    obj.create()
    Factory.close()
    Local.work()
    local.build()
    TypeOnly.create()
    Hidden.create()
    LocalType.create()
    let value = new Local()
    value.build()
    return Factory.create().ready
}
function shadow(Factory: unknown, Local: unknown) { Factory.create(); Local.build() }`
	g, _, err := cg.Analyze(t.Context(), "boundaries", []cg.Document{
		{Path: "use.ts", Content: []byte(use)},
		{Path: "model.ts", Content: []byte(`export class Factory { static create(): Promise<Factory> { throw 0 }; close() {}; ready = true }`)},
		{Path: "types.ts", Content: []byte(`export type { Factory as Hidden } from "./model"
import { Factory } from "./model"
export type { Factory as LocalType }`)},
	}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	hits := 0
	for _, r := range g.Relations() {
		if r.Location.Path != "use.ts" || r.Kind != cg.Reads && r.Kind != cg.Calls {
			continue
		}
		n, _ := g.Node(r.Target)
		if n.Kind != cg.Method && n.Kind != cg.Field {
			continue
		}
		if n.QualifiedName != "Factory.create" || r.Location.StartByte != strings.Index(use, "Factory.create().ready") || r.Kind != cg.Calls {
			t.Errorf("unexpected %s to %s on line %d", r.Kind, n.QualifiedName, r.Location.Line)
		}
		hits++
	}
	if hits != 1 {
		t.Fatalf("got %d targets, want only the unshadowed static call", hits)
	}
}

// +case=The lexical receiver of a static method looks up the static side, including inherited methods.
func TestStaticMethodLexicalReceiver(t *testing.T) {
	const src = `class Base { static pick() {} }
class Child extends Base {
    pick() {}
    static fromClass() { this.pick() }
    fromInstance() { this.pick() }
}`
	g, _, err := cg.Analyze(t.Context(), "lexical", []cg.Document{{Path: "entry.ts", Content: []byte(src)}}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"Child.fromClass": "Base.pick", "Child.fromInstance": "Child.pick"}
	for _, r := range g.Relations() {
		if r.Kind != cg.Calls {
			continue
		}
		from, _ := g.Node(r.Source)
		to, _ := g.Node(r.Target)
		if want[from.QualifiedName] != to.QualifiedName || r.Confidence != cg.Constrained {
			t.Errorf("unexpected call %s -> %s (%s)", from.QualifiedName, to.QualifiedName, r.Confidence)
		}
		delete(want, from.QualifiedName)
	}
	if len(want) > 0 {
		t.Fatalf("missing calls %v", want)
	}
}

// +case=A generic alias preserves concrete callback parameters. Unsubstituted parameters stay unknown.
func TestGenericAliasCallback(t *testing.T) {
	const model = `export interface Context { label: string }
export interface Job<T> { run(context: Context, value: T): void }
export type View<T> = Job<T>`
	const use = `import type { View } from "./model"
interface T { label: string }
export function build<T>(): View<T> {
    return {run(ctx, value) { return [ctx.label, value.label] }}
}`
	g, _, err := cg.Analyze(t.Context(), "aliases", []cg.Document{
		{Path: "model.ts", Content: []byte(model)},
		{Path: "use.ts", Content: []byte(use)},
	}, cg.Options{Admission: cg.AnalysisAdmission()})
	if err != nil {
		t.Fatal(err)
	}
	hits := 0
	for _, r := range g.Relations() {
		if r.Location.Path != "use.ts" || r.Kind != cg.Reads {
			continue
		}
		n, _ := g.Node(r.Target)
		if n.Name != "label" {
			continue
		}
		if n.Location.Path != "model.ts" || r.Location.StartByte != strings.Index(use, "ctx.label")+len("ctx.") || r.Confidence != cg.Constrained {
			t.Errorf("unexpected label binding at %+v -> %s", r.Location, n.QualifiedName)
		}
		hits++
	}
	if hits != 1 {
		t.Fatalf("got %d reads, want only ctx.label", hits)
	}
}

// +case=Sibling pattern names share one initializer. They shadow outer names without taking ownership of the call.
func TestDestructuringKeepsInitializerOwner(t *testing.T) {
	const use = `import { load } from "./source"
function outer() {}
export function run() {
    const { value: outer, nested: [item] } = load()
    outer()
    return item
}`
	for _, ext := range []string{".js", ".ts", ".tsx"} {
		t.Run(ext, func(t *testing.T) {
			path := "use" + ext
			g, report, err := cg.Analyze(t.Context(), "bindings", []cg.Document{
				{Path: "source" + ext, Content: []byte("export function load() { throw 0 }")},
				{Path: path, Content: []byte(use)},
			}, cg.Options{})
			if err != nil {
				t.Fatal(err)
			}
			if hasDiagnostic(report, "unsupported_declaration") {
				t.Fatal(report.Gaps())
			}
			for _, n := range g.Nodes() {
				if n.Kind == cg.Variable && (n.Name == "outer" || n.Name == "item") {
					t.Errorf("unexpected variable %s", n.Name)
				}
			}
			calls := 0
			for _, r := range g.Relations() {
				if r.Kind != cg.Calls || r.Location.Path != path {
					continue
				}
				from, _ := g.Node(r.Source)
				to, _ := g.Node(r.Target)
				if from.Name != "run" || to.Name != "load" || to.Location.Path != "source"+ext {
					t.Errorf("unexpected call %s -> %s", from.QualifiedName, to.QualifiedName)
				}
				calls++
			}
			if calls != 1 {
				t.Fatalf("got %d calls, want run -> load", calls)
			}
		})
	}
}

// +case=Projected callback contracts keep the concrete parameter declared on the interface across generic aliases and imports.
func TestProjectedMemberBindings(t *testing.T) {
	const model = `export class Store { save() {} }
export interface Context { store: Store }
export interface Job<T> {
    run(context: Context, input: T): void
    skip(context: Context): void
    info: Context
}`
	const aliases = `import type { Job } from "./model"
export type Public<T> = Omit<Job<T>, "skip">
export type Info = Pick<Public<number>, ('info' | /* retained */ 'run')>`
	const use = `import type { Public, Info } from "./aliases"
interface Context { store: never }
interface T { store: never }
export function build<T>(): Public<T> {
    return {
        run: (ctx, input) => { ctx.store.save(); input.store },
        skip(ctx) { ctx.store },
    }
}
export function use(info: Info, narrow: Pick<Info, "info">, more: Omit<Info, "info" | "run">) {
    info.info.store.save()
    narrow.info.store.save()
    more.info.store.save()
}
const methods: Pick<Info, "run"> = { run(ctx) { ctx.store.save() } }
const excluded: Omit<Info, "run"> = { run(ctx) { ctx.store.save() } }`
	for _, ext := range []string{".ts", ".tsx"} {
		t.Run(ext, func(t *testing.T) {
			path := "use" + ext
			g, _, err := cg.Analyze(t.Context(), "projections", []cg.Document{
				{Path: "model.ts", Content: []byte(model)},
				{Path: "aliases.ts", Content: []byte(aliases)},
				{Path: path, Content: []byte(use)},
			}, cg.Options{Admission: cg.AnalysisAdmission()})
			if err != nil {
				t.Fatal(err)
			}
			want := map[int]cg.RelationKind{
				strings.Index(use, "ctx.store.save();"):        cg.Calls,
				strings.Index(use, "info.info.store.save()"):   cg.Calls,
				strings.Index(use, "narrow.info.store.save()"): cg.Calls,
				strings.Index(use, "ctx.store.save() } }"):     cg.Calls,
			}
			for _, r := range g.Relations() {
				if r.Location.Path != path || r.Kind != cg.Calls && r.Kind != cg.Reads {
					continue
				}
				n, _ := g.Node(r.Target)
				if n.Name == "store" && (n.Location.Path != "model.ts" || r.Confidence != cg.Constrained) {
					t.Errorf("unexpected store at %+v -> %s", r.Location, n.QualifiedName)
				}
				if n.Name != "save" {
					continue
				}
				at := r.Location.StartByte
				if want[at] != r.Kind || n.Location.Path != "model.ts" || r.Confidence != cg.Constrained {
					t.Errorf("unexpected save at %+v -> %s (%s)", r.Location, n.QualifiedName, r.Confidence)
				}
				delete(want, at)
			}
			if len(want) != 0 {
				t.Errorf("missing projected dependencies at %v", want)
			}
		})
	}
}

// +case=Unknown keys, shadowed utilities and cyclic aliases cannot grant access to an underlying member.
func TestProjectedMemberBoundaries(t *testing.T) {
	const source = `interface Model { visible: string; hidden: string }
type A<T> = Omit<B<T>, "hidden">
type B<T> = A<T>
function check<K extends keyof Model>(a: Omit<Model, K | "hidden">, b: Pick<Model, K>, c: A<number>) {
    return [a.visible, b.visible, c.visible]
}
function escaped(x: Omit<Model, "h\u0069dden">, y: Omit<Model, keyof Model>) {
    return [x.visible, y.visible]
}
function mixed<K>(x: Omit<Model, "hidden" | K>, y: Pick<Model, "visible" | keyof K>) {
    return [x.visible, y.visible]
}
function shadow<Omit>(x: Omit<Model, "hidden">) { return x.visible }
namespace inner {
    type Pick<T,K> = { different: string }
    function shadow(x: Pick<Model, "visible">) { return x.visible }
}`
	g, _, err := cg.Analyze(t.Context(), "boundaries", []cg.Document{{Path: "use.ts", Content: []byte(source)}}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	// The SDK decodes the escaped key to "hidden", leaving only x.visible
	// in escaped(). Open keys and recursive aliases still lack proof.
	want := strings.Index(source, "return [x.visible") + len("return [x.")
	found := false
	for _, r := range g.Relations() {
		if r.Kind != cg.Reads && r.Kind != cg.BindsTo {
			continue
		}
		if n, _ := g.Node(r.Target); n.Name == "visible" {
			if r.Location.StartByte != want || n.QualifiedName != "Model.visible" {
				t.Errorf("unexpected projection at %+v to %s", r.Location, n.QualifiedName)
			} else if r.Kind == cg.Reads {
				found = true
			}
		}
	}
	if !found {
		t.Error("escaped key should preserve Model.visible")
	}
}

// +case=An imported declaration named Pick supplies its own members even when its arguments resemble the built-in utility.
func TestProjectedMemberShadowedImport(t *testing.T) {
	const model = `export interface Pick<T,K> { own: string }
export interface Model { visible: string }`
	const use = `import type { Pick, Model } from "./model"
function read(input: Pick<Model, "visible">) { return [input.own, input.visible] }`
	g, _, err := cg.Analyze(t.Context(), "shadowed", []cg.Document{
		{Path: "model.ts", Content: []byte(model)},
		{Path: "use.ts", Content: []byte(use)},
	}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	hits := 0
	for _, r := range g.Relations() {
		if r.Location.Path != "use.ts" || r.Kind != cg.Reads {
			continue
		}
		n, _ := g.Node(r.Target)
		if n.Name == "visible" {
			t.Errorf("unexpected utility binding at %+v", r.Location)
		}
		if n.Name == "own" && n.Location.Path == "model.ts" {
			hits++
		}
	}
	if hits != 1 {
		t.Fatalf("got %d reads of Pick.own, want one", hits)
	}
}

// +case=A function-valued property owns its body without declaring its key as a lexical name.
// +link=component://docs/frontend/javascript.md#模块绑定
func TestObjectCallbackOwners(t *testing.T) {
	const src = `import {work, Job} from "./lib"
export function make() {
  return {
    run: async () => work(),
    create: function () { return new Job() },
    stream: function* () { yield work() },
    shadow: work => work(),
    later: () => () => work(),
    [key]: () => work(),
    plain: work,
  }
}
function outside(){run()}
`
	for _, ext := range []string{".js", ".ts", ".tsx"} {
		for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
			for _, policy := range []*cg.AdmissionPolicy{nil, cg.AnalysisAdmission()} {
				g, _, err := cg.Analyze(t.Context(), "callbacks", []cg.Document{
					{Path: "app" + ext, Content: []byte(src)},
					{Path: "lib" + ext, Content: []byte("export function work(){} export class Job {}")},
				}, cg.Options{Level: level, Admission: policy})
				if err != nil {
					t.Fatal(err)
				}
				want := map[string]string{"make.run": "work", "make.create": "Job", "make.stream": "work", "make.later.=>": "work", "make.=>": "work"}
				for _, edge := range g.Relations() {
					if edge.Kind != cg.Calls {
						continue
					}
					owner, _ := g.Node(edge.Source)
					target, _ := g.Node(edge.Target)
					kind := cg.Property
					if owner.Name == "=>" {
						kind = cg.Function
					}
					if owner.Kind != kind || want[owner.QualifiedName] != target.Name || target.Location.Path != "lib"+ext {
						t.Errorf("%s %s unexpected call %s -> %s", ext, level, owner.QualifiedName, target.QualifiedName)
					}
					delete(want, owner.QualifiedName)
				}
				if len(want) > 0 {
					t.Errorf("%s %s admission=%t missing calls %v", ext, level, policy != nil, want)
				}
			}
		}
	}
}

// +case=Destructured callback parameters hide both imports and outer variables.
// Method signatures and unrelated literal methods do not implement an unknown receiver.
// +link=component://docs/frontend/javascript.md#模块绑定
func TestCallbackBindingBoundaries(t *testing.T) {
	const source = `import {work} from "./lib"
interface Other { push(x: unknown): void }
const unrelated = { send() {} }
export const hooks = {
  run: ({ work, item: local, ...rest }) => {
    work()
    local()
    rest.send()
    rest.push(1)
  },
}
const local = work
`
	g, _, err := cg.Analyze(t.Context(), "shadows", []cg.Document{
		{Path: "app.ts", Content: []byte(source)},
		{Path: "lib.ts", Content: []byte("export function work(){}")},
	}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var callback cg.Node
	for _, n := range g.Nodes() {
		if n.QualifiedName == "hooks.run" && n.Kind == cg.Property {
			callback = n
			break
		}
	}
	if callback.Kind != cg.Property {
		t.Fatal("missing hooks.run property")
	}
	for _, r := range g.Relations() {
		if r.Source == callback.ID && r.Kind.IsDependency() {
			t.Errorf("callback inherited an unrelated binding: %+v", r)
		}
	}
}

// +case=An object key does not join the export set for a same-named function.
func TestCallbackExportIsolation(t *testing.T) {
	const source = `export function run() {}
export default {run: () => run()}
`
	g, _, err := cg.Analyze(t.Context(), "exports", []cg.Document{
		{Path: "app.ts", Content: []byte("import {run} from './lib'; run()")},
		{Path: "lib.ts", Content: []byte(source)},
	}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	hits := 0
	for _, r := range g.Relations() {
		if r.Kind != cg.Calls {
			continue
		}
		target, _ := g.Node(r.Target)
		if target.Kind != cg.Function || target.Name != "run" {
			t.Fatal(target)
		}
		hits++
	}
	if hits != 2 {
		t.Fatalf("got %d calls to exported function", hits)
	}
}

// +case=Sibling literals have distinct source identities. Defining a deferred function never implies calling it.
// +link=component://docs/frontend/javascript.md#模块绑定
func TestDeferredFunctionOwners(t *testing.T) {
	const src = `import {work} from "./lib"
export function make() {
  const actions = [() => work(), () => work(), function* () { yield work() }]
  let callback
  callback = (async () => work())
  return () => () => work()
}
`
	for _, ext := range []string{".js", ".ts", ".tsx"} {
		for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
			g, _, err := cg.Analyze(t.Context(), "deferred", []cg.Document{
				{Path: "app" + ext, Content: []byte(src)},
				{Path: "lib" + ext, Content: []byte("export function work(){}")},
			}, cg.Options{Level: level, Admission: cg.AnalysisAdmission()})
			if err != nil {
				t.Fatal(err)
			}
			owners := map[string]bool{}
			for _, edge := range g.Relations() {
				if edge.Kind != cg.Calls {
					continue
				}
				owner, _ := g.Node(edge.Source)
				target, _ := g.Node(edge.Target)
				at := edge.Location.StartByte
				token := "=>"
				if strings.HasSuffix(src[:at], "yield ") {
					token = "function"
				}
				if owner.Kind != cg.Function || owner.Name != token || owner.NameLocation == nil || owner.NameLocation.StartByte != strings.LastIndex(src[:at], token) || target.Name != "work" || target.Location.Path != "lib"+ext {
					t.Fatalf("%s %s unexpected call %+v to %s", ext, level, owner, target.QualifiedName)
				}
				owners[owner.ID] = true
			}
			if len(owners) != 5 {
				t.Fatalf("%s %s got %d distinct callers", ext, level, len(owners))
			}
		}
	}
}

// +case=A default export selects its own expression, even with other literals at module scope.
func TestLiteralExportIdentity(t *testing.T) {
	const lib = `let other
other = () => 0
other = function run() {}
export function run() {}
export default () => 1`
	g, _, err := cg.Analyze(t.Context(), "exports", []cg.Document{
		{Path: "lib.ts", Content: []byte(lib)},
		{Path: "app.ts", Content: []byte("import fn, {run} from './lib'; fn(); run()")},
	}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := map[int]bool{strings.LastIndex(lib, "=>"): true, strings.LastIndex(lib, "run"): true}
	for _, r := range g.Relations() {
		if r.Kind != cg.Calls || r.Location.Path != "app.ts" {
			continue
		}
		n, _ := g.Node(r.Target)
		if n.NameLocation == nil || !want[n.NameLocation.StartByte] || r.Confidence != cg.Exact {
			t.Fatalf("unexpected exported function %v, call %v", n, r)
		}
		delete(want, n.NameLocation.StartByte)
	}
	if len(want) != 0 {
		t.Fatalf("missing exports %v", want)
	}
}

// +case=An applied type can supply a member type across documents. A shadowing method parameter or unknown argument cannot.
// +link=component://docs/frontend/README.md
func TestAppliedMemberTypes(t *testing.T) {
	const model = `export interface Row { title: string }
export interface Box<T> { payload: T; rows: T[] }
export interface Page extends Box<Row> {}
export type Result = Box<Page>
export class Store<T> {
    get current(): T { throw 0 }
    load(): Promise<T> { throw 0 }
    other<T>(): T { throw 0 }
}`
	const use = `import { Box, Store, Result, Row } from "./model"
import * as lib from "./model"
export async function read(r: Result, b: Box<Box<Row>>, s: Store<Row>, q: lib.Box<Row>, unknown: Box<unknown>) {
    r.payload.rows.map(row => row.title)
    return [b.payload.payload.title, s.current.title, (await s.load()).title, q.payload.title,
            s.other().title, unknown.payload.title]
}`
	checkMemberReads(t, model, use, "title", map[string]string{
		"row.title": "Row.title", "b.payload.payload.title": "Row.title",
		"s.current.title": "Row.title", "(await s.load()).title": "Row.title", "q.payload.title": "Row.title",
	}, cg.Constrained)
}

// +case=Enum qualifiers use namespace lookup, while typeof queries the
// value declaration. Neither licenses a runtime read through a type-only import.
// +link=component://docs/frontend/typescript.md#可见性与类型关系
func TestEnumTypeMembers(t *testing.T) {
	const model = `export enum State { Idle, Ready = "ready" }
export class Other { static Ready = 1 }`
	const use = `import type {State as S, Other} from "../api/public"
import type * as lib from "../api/public"
export type First = S.Ready
export type Second = lib.State.Idle
export type Third = typeof S.Idle
export type Fourth = typeof lib.State.Ready
export type Choice = S.Idle | S.Ready
export type Generic<S> = S.Ready
export function local(S: unknown) {
  type ViaNamespace = S.Idle
  type Hidden = typeof S.Ready
}
export function invalid() { return S.Ready }
export type Wrong = Other.Ready
export type Missing = S.Missing
export function nested() {
  enum S { Ready }
  type Local = S.Ready
}`
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		for _, path := range []string{"app/use.ts", "app/use.tsx"} {
			g, report, err := cg.Analyze(t.Context(), "enum", []cg.Document{
				{Path: "model/state.ts", Content: []byte(model)},
				{Path: "api/public.ts", Content: []byte("export type { State, Other } from '../model/state'")},
				{Path: path, Content: []byte(use)},
			}, cg.Options{Level: level, Admission: cg.AnalysisAdmission()})
			if err != nil {
				t.Fatal(err)
			}
			want := map[int]string{}
			for _, suffix := range []string{"First = S.Ready", "Second = lib.State.Idle", "Third = typeof S.Idle", "Fourth = typeof lib.State.Ready", "Choice = S.Idle", "| S.Ready", "Generic<S> = S.Ready", "ViaNamespace = S.Idle"} {
				name := suffix[strings.LastIndex(suffix, ".")+1:]
				want[strings.Index(use, suffix)+len(suffix)-len(name)] = "State." + name
			}
			for _, edge := range g.Relations() {
				if edge.Location.Path != path || edge.Kind != cg.UsesType && edge.Kind != cg.Reads && edge.Kind != cg.Writes && edge.Kind != cg.Calls {
					continue
				}
				n, _ := g.Node(edge.Target)
				if n.Location == nil || n.Location.Path != "model/state.ts" || n.Name != "Ready" && n.Name != "Idle" {
					continue
				}
				at := edge.Location.StartByte
				if want[at] != n.QualifiedName || edge.Kind != cg.UsesType || edge.Confidence != cg.Exact {
					t.Errorf("%s %s line %d: %s %s %s", level, path, edge.Location.Line, edge.Kind, n.QualifiedName, edge.Confidence)
				}
				delete(want, at)
				checkDependencyEvidence(t, g, edge.ID)
			}
			for _, d := range report.Gaps() {
				if d.Location.Path == path && (d.Location.Line <= 8 || d.Location.Line == 10) {
					t.Errorf("%s %s line %d: %s %s", level, path, d.Location.Line, d.Message, d.Reason)
				}
			}
			if len(want) > 0 {
				t.Fatalf("%s %s missing %v", level, path, want)
			}
		}
	}
}

// +case=Only a value binding to the enum object can prove a constant read.
// +link=component://docs/frontend/README.md
func TestEnumMemberReads(t *testing.T) {
	const model = `export enum State { Idle, Ready = "ready" }`
	const use = `import { State as S } from "./model"
import * as lib from "./model"
import type { State } from "./model"
const alias = S
function read() { return [S.Ready, lib.State.Ready, alias.Ready, S.Idle] }
function viaQuery(e: typeof State) { return e.Ready }
function shadow(S: unknown) { return S.Ready }
function invalid(s: State) { S.Ready = 0; S.Ready(); return [State.Ready, s.Ready] }`
	checkMemberReads(t, model, use, "Ready", map[string]string{
		"S.Ready": "State.Ready", "lib.State.Ready": "State.Ready", "alias.Ready": "State.Ready", "return e.Ready": "State.Ready",
	}, cg.Exact)
	checkMemberReads(t, model, use, "Idle", map[string]string{"S.Idle": "State.Idle"}, cg.Exact)
}

func checkMemberReads(t *testing.T, model, use, name string, expressions map[string]string, confidence cg.Confidence) {
	t.Helper()
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		docs := []cg.Document{{Path: "model.ts", Content: []byte(model)}, {Path: "use.ts", Content: []byte(use)}}
		g, report, err := cg.Analyze(t.Context(), "members", docs, cg.Options{Level: level})
		if err != nil {
			t.Fatal(err)
		}
		want := map[int]string{}
		for expr, target := range expressions {
			want[strings.Index(use, expr)+len(expr)-len(name)] = target
		}
		for _, r := range g.Relations() {
			if r.Location.Path != "use.ts" || r.Kind != cg.Reads && r.Kind != cg.Writes && r.Kind != cg.Calls {
				continue
			}
			n, _ := g.Node(r.Target)
			if n.Name != name {
				continue
			}
			at := r.Location.StartByte
			if n.Location.Path != "model.ts" || n.QualifiedName != want[at] || r.Kind != cg.Reads || r.Confidence != confidence || len(r.Evidence) == 0 || r.Evidence[0].Basis != "typed_member" {
				t.Errorf("%s at %d unexpected %s %s %s %v", level, at, r.Kind, n.QualifiedName, r.Confidence, r.Evidence)
			}
			delete(want, at)
		}
		if len(want) > 0 {
			t.Errorf("%s missing %v, diagnostics %+v", level, want, report.Gaps())
		}
	}
}
