package semantics_test

import (
	"slices"
	"testing"

	cg "github.com/compforge/codegraph"
)

// +case=Two instances share source declarations but produce distinct member targets.
// +link=component://docs/analysis.md#泛型实例化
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
	for _, level := range []cg.AnalysisLevel{cg.O1, cg.O2} {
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
		g, r, err := cg.Build(t.Context(), "generic", docs, cg.Options{Level: level})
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
				t.Errorf("%s %s missing %v diagnostics %+v", level, file, missing, r.Diagnostics)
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
