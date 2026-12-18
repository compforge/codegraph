package semantics_test

import (
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
)

// +case=An inferred property can supply a cross-document call without
// manufacturing a declaration for its anonymous container.
// +link=component://docs/analysis.md#对象字面量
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
// +link=component://docs/analysis.md#对象字面量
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
	for _, level := range []cg.AnalysisLevel{cg.O1, cg.O2} {
		docs := []cg.Document{{Path: "model/items.ts", Content: []byte(model)}, {Path: "app/use.ts", Content: []byte(use)}}
		g, report, err := cg.Build(t.Context(), "properties", docs, cg.Options{Level: level, Admission: cg.AnalysisAdmission()})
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
			checkDependencyEvidence(t, g, r.ID)
			delete(want, at)
		}
		if len(want) != 0 {
			t.Fatalf("%s missing %v, diagnostics %+v", level, want, report.Diagnostics)
		}
		gaps := map[int]string{
			strings.Index(use, "item.run()"):                  "dynamic_call",
			strings.Index(use, "mixed.row") + len("mixed."):   "unresolved_reference",
			strings.Index(use, "hidden.row") + len("hidden."): "unresolved_reference",
		}
		for _, d := range report.Diagnostics {
			if d.Location.Path == "app/use.ts" && gaps[d.Location.StartByte] == d.Code {
				delete(gaps, d.Location.StartByte)
			}
		}
		if len(gaps) != 0 {
			t.Fatalf("%s missing diagnostics %v, got %+v", level, gaps, report.Diagnostics)
		}
	}
}

// +case=One key reached through two spreads is one candidate alongside a distinct declared member.
// +link=component://docs/analysis.md#对象字面量
func TestTypeScriptUnionPropertyOrigins(t *testing.T) {
	const model = `export interface Item { id: number }
export function make() { return { id: 1, unused: 2 } }`
	const use = `import { Item, make } from "../model/items"
export function use(x: Item, flag: boolean, other: boolean) {
  const item = flag ? x : other ? { ...make() } : { ...make(), extra: 1 }
  return item.id
}`
	docs := []cg.Document{{Path: "model/items.ts", Content: []byte(model)}, {Path: "app/use.ts", Content: []byte(use)}}
	g, _, err := cg.Build(t.Context(), "origins", docs, cg.Options{Level: cg.O2})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range g.Nodes() {
		if n.Kind == cg.Property && n.Name == "unused" {
			t.Fatal("unselected key published")
		}
	}
	want := map[int]bool{strings.Index(model, "id: number"): true, strings.Index(model, "id: 1"): true}
	for _, r := range g.Relations() {
		if r.Location.Path != "app/use.ts" || r.Location.StartByte != strings.LastIndex(use, "id") || r.Kind != cg.Reads {
			continue
		}
		n, _ := g.Node(r.Target)
		if n.NameLocation == nil || !want[n.NameLocation.StartByte] || r.Confidence != cg.Constrained {
			t.Fatalf("unexpected candidate %+v", n)
		}
		checkDependencyEvidence(t, g, r.ID)
		delete(want, n.NameLocation.StartByte)
	}
	if len(want) != 0 {
		t.Fatalf("missing candidates %v", want)
	}
}
