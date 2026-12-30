package semantics_test

import (
	"slices"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=Two instances share source declarations but produce distinct member targets.
// +link=component://docs/compiler/analysis.md#泛型实例化
func TestTypeScriptInstantiation(t *testing.T) {
	const lib = `export interface Box<T> { current:T; map<T>(arg:T):T; get():T }
export type Alias<U> = Box<U>
export type View<X> = Omit<Alias<X>, "get">
export type Identity<T> = T
export function create<V>(value:V): Alias<V> {return {current:value} as Alias<V>}
export function id<T>(value:T): Identity<T> { return value }
export function each<T>(visit:(value:T)=>void):void {}
export interface Task<T> { run(x:T):void }
export type Job<T> = Task<T>`
	const model = `export class A { save(){} }
export class B { save(){} }`
	const api = `import { A, B } from "../model/items"
import { Alias, View, create, id } from "../lib/box"
export const left:View<A> = create<A>(new A())
export const right = create<B>(new B())
export const direct = id<B>(new B())
export const nested:Alias<Alias<A>> = create<Alias<A>>(create<A>(new A()))`
	const use = `import { left,right,direct,nested } from "../api/index"
class A { save(){} }
export function run() {
 left.current.save()
 right.current.save()
 direct.save()
 nested.current.current.save()
 right.get().save()
}`
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		docs := []cg.Document{
			{Path: "lib/box.ts", Content: []byte(lib)},
			{Path: "api/index.ts", Content: []byte(api)},
			{Path: "model/items.ts", Content: []byte(model)},
			{Path: "client/use.ts", Content: []byte(use)},
			{Path: "other/use.ts", Content: []byte(`import { A,B } from "../model/items"
import { Alias, Job, each, create } from "../lib/box"
export function test<T>(box:Alias<A>, other:Alias<T>, item:B){
 box.map<B>(item).save()
 each<A>(x=>x.save())
 const job:Job<B>={run(x){x.save()}}
 other.current.save()
 create<unknown>(item).current.save()
}`)},
		}
		g, r, err := cg.Analyze(t.Context(), "generic", docs, cg.Options{Level: level})
		if err != nil {
			t.Fatal(err)
		}
		expected := map[string]map[int]string{"client/use.ts": {4: "A.save", 5: "B.save", 6: "B.save", 7: "A.save", 8: "B.save"}, "other/use.ts": {4: "B.save", 5: "A.save", 6: "B.save"}}
		var proof string
		partial := map[int]bool{7: true, 8: true}
		for _, rel := range g.Relations() {
			target, _ := g.Node(rel.Target)
			if rel.Kind == cg.Reads && rel.Location.Path == "other/use.ts" && target.QualifiedName == "Box.current" {
				delete(partial, rel.Location.Line)
			}
			if rel.Kind != cg.Calls {
				continue
			}
			if target.Name != "save" {
				continue
			}
			at := rel.Location
			if target.Location.Path != "model/items.ts" || target.QualifiedName != expected[at.Path][at.Line] || rel.Confidence != cg.Constrained {
				t.Errorf("%s %s:%d unexpected call %s %s", level, at.Path, at.Line, target.QualifiedName, rel.Confidence)
			}
			if at.Path == "client/use.ts" && at.Line == 4 {
				proof = rel.ID
			}
			delete(expected[at.Path], at.Line)
		}
		if len(partial) > 0 {
			t.Errorf("%s missing known member on unresolved type at %v", level, partial)
		}
		for file, missing := range expected {
			if len(missing) > 0 {
				t.Errorf("%s %s missing %v diagnostics %+v", level, file, missing, r.Gaps())
			}
		}
		for _, label := range []string{"Document", "Directory"} {
			rows := query(t, g, "MATCH (:"+label+")-[d:depends_on]->(:"+label+") RETURN d", nil)
			n := 0
			for _, row := range rows {
				if slices.Contains(row["d"].(cg.Relation).SourceRelationIDs, proof) {
					n++
				}
			}
			if n != 1 {
				t.Errorf("%s %s lost original call evidence %q", level, label, proof)
			}
		}
		if got := g.Find("lib/box.ts", cg.Property, "Box.current"); len(got) != 1 {
			t.Errorf("expected one current declaration, got %d", len(got))
		}
	}
}

// +case=Only omitted type arguments can use defaults. A default may
// reference earlier parameters without changing the generic declaration.
// +link=component://docs/compiler/analysis.md#泛型默认实参
func TestTypeScriptTypeDefaults(t *testing.T) {
	const model = `export class Row { save() {} }
export class Other { save() {} }
export interface Base { save():void }`
	const api = `import { Row, Other, Base } from "../model/items"
export interface Box<T=Row> { value:T }
export interface Child extends Box {}
export interface Table<T=Row> { [key:string]:T }
export type Alias<T=Row> = Box<T>
export type Identity<T=Row> = T
export type Chain<T=Row,U=T,V=Box<U>> = V
export type Broken<T=T> = T
export type Forward<T=U,U=Row> = T
export interface Spec<Input, Output, Prepared=Input> { run(context: string, value: Prepared): Output }
export function define<Input, Output, Prepared=Input>(spec: Spec<Input, Output, Prepared>) {}
export function visit<T=Row>(fn:(value:T)=>void) {}
export function make<T extends Base=Row>():T {throw 0}
export function load<T,U=T>(x:T):U {throw 0}
export function pick<T=Row>(x?:T):T {throw 0}
export function collect<T,U=T[]>(x:T):U {throw 0}
export function from<T=Row,U=Box<T>>():U {throw 0}
export function convert<T=Row>(x:T):T {return x}
export function infer<T=Row>(cb:(x:T)=>string):T {throw 0}
export class Holder<T=Row> { value!:T; constructor(seed?:T){} }
export function unwrap<T=Row>(input:{value:T}):T {throw 0}
export function first<T=Row>(...items:T[]):T {throw 0}
export function two<T=Row>(a:T, b?:T):T {throw 0}
export function consume<T=Row,U=T>(a:T,b?:U):U {throw 0}
export type Independent<T=unknown,U=Row> = U
export type Later<A=Box<B>,B=Row>=A
export type Nested<T=Row,U=Box<T>> = U
export type Project<T=Box<Row>,U=T["value"]>=U
export class Store<T=Row> { value!:T; get<U=T>():U {throw 0} }`
	const head = `import { Other, Row as Item } from "../model/items"
import { Box, Child, Table, Alias, Identity, Chain, Broken, Forward, Spec, Store, define, visit, make, load, pick, collect, from, convert, infer, Nested, Later, Independent, Project, Holder, unwrap, first, two, consume } from "../api/list"
class Row { save() {} }
export function check(unknownValue:unknown, args:Other[]) {
`
	row, other := []string{"Row.save"}, []string{"Other.save"}
	for _, tc := range []struct {
		name, expr string
		want       []string
	}{
		{"declaration scope", `const a:Box=missing; a.value.save()`, row},
		{"explicit", `const a:Box<Other>=missing; a.value.save()`, other},
		{"alias", `const a:Alias=missing; a.value.save()`, row},
		{"direct alias", `const a:Identity=missing; a.save()`, row},
		{"chain", `const a:Chain=missing; a.value.save()`, row},
		{"partial chain", `const a:Chain<Other>=missing; a.value.save()`, other},
		{"overridden chain", `const a:Chain<Item,Other>=missing; a.value.save()`, other},
		{"inherited", `const a:Child=missing; a.value.save()`, row},
		{"index", `const a:Table=missing; a["x"].save()`, row},
		{"contract", `const a:Spec<Other,void>={run:(ctx,item)=>item.save()}`, other},
		{"call contract", `define<Other,void>({run:(ctx,item)=>item.save()})`, other},
		{"call override", `define<Other,void,Item>({run:(ctx,item)=>item.save()})`, row},
		{"callback", `visit(item=>item.save())`, row},
		{"no arguments", `make().save()`, row},
		{"explicit call", `make<Other>().save()`, other},
		{"inferred", `convert(new Other()).save()`, other},
		{"dependent", `load(new Other()).save()`, other},
		{"array", `collect(new Other())[0].save()`, other},
		{"nested", `from().value.save()`, row},
		{"optional", `pick().save()`, row},
		{"context wins", `const r:Other=infer(item=>item.save())`, other},
		{"constructor", `new Store().value.save()`, row},
		{"method", `new Store<Other>().get().save()`, other},
		{"different instances", `from().value.save(); from<Other>().value.save()`, []string{"Other.save", "Row.save"}},
		{"explicit unknown", `const a:Box<unknown>=missing; a.value.save()`, nil},
		{"explicit unresolved", `make<Unknown>().save()`, nil},
		{"unknown inference", `convert(unknownValue).save()`, nil},
		{"independent slot", `const a:Independent=missing; a.save()`, row},
		{"default under alias", `const a:Nested<Other>=missing; a.value.save()`, other},
		{"indexed default", `const a:Project=missing; a.save()`, row},
		{"late reference", `const a:Later=missing; a.value.save()`, nil},
		{"optional second", `two(new Other()).save()`, other},
		{"supplied second", `consume(new Other(),new Item()).save()`, row},
		{"inferred and omitted", `consume(new Other()).save()`, other},
		{"unresolved second", `consume(new Other(),unknownValue).save()`, nil},
		{"explicit prefix", `consume<Other>(new Other()).save()`, other},
		{"other receiver", `new Store<Other>().get<Item>().save()`, row},
		{"constructor with operand", `new Holder(new Other()).value.save()`, other},
		{"property before default", `unwrap({value:new Other()}).save()`, other},
		{"unknown property blocks default", `unwrap({value:unknownValue}).save()`, nil},
		{"unmodelled rest inference", `first(new Other()).save()`, other},
		{"unknown rest", `first(unknownValue).save()`, nil},
		{"typed callback", `infer((x:Other)=>"").save()`, other},
		{"unknown callback", `infer((x:unknown)=>"").save()`, nil},
		{"wrong callback result", `infer((x:Other)=>1).save()`, nil},
		{"implicit callback", `infer(x=>"").save()`, row},
		{"omitted rest", `first().save()`, row},
		{"unknown spread", `pick(...args).save()`, nil},
		{"cyclic", `const a:Broken=missing; a.save()`, nil},
		{"forward reference", `const a:Forward=missing; a.save()`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.expr+"\n}", tc.want) })
	}
}
