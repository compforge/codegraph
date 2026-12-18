package semantics_test

import "testing"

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
