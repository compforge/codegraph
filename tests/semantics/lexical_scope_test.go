package semantics_test

import (
	"context"
	"strings"
	"testing"

	"github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

func TestLexicalControlBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, source string
		want         int
	}{
		{"catch", "function work(){} function entry(){try{}catch(work){work();}work();}", 1},
		{"for let", "function work(){} function entry(){for(const work of []){work();}work();}", 1},
		{"block let", "function work(){} function entry(){{let work:any;work();}work();}", 1},
		{"block var", "function work(){} function entry(){{var work:any;}work();}", 0},
		{"destructure", "function work(){} function entry({work}:any){work();}", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, _, err := codegraph.Analyze(context.Background(), tc.name, []codegraph.Document{{Path: "a.ts", Content: []byte(tc.source)}}, codegraph.Options{})
			if err != nil {
				t.Fatal(err)
			}
			got := 0
			for _, r := range g.Relations() {
				if r.Kind == codegraph.Calls && r.Confidence == codegraph.Exact {
					got++
				}
			}
			if got != tc.want {
				t.Fatalf("calls=%d want=%d", got, tc.want)
			}
		})
	}
}
func TestReceiverHintsFollowVisibleBinding(t *testing.T) {
	source := "class A{run(){}} class B{run(){}} function entry(){let x=new A(); {let x=new B(); x.run();} x.run();}"
	g, _, err := codegraph.Analyze(context.Background(), "receiver", []codegraph.Document{{Path: "a.ts", Content: []byte(source)}}, codegraph.Options{})
	if err != nil {
		t.Fatal(err)
	}
	first, last := strings.Index(source, "x.run()"), strings.LastIndex(source, "x.run()")
	seen := map[int]string{}
	for _, r := range g.Relations() {
		if r.Kind == codegraph.Calls && (r.Location.StartByte == first || r.Location.StartByte == last) {
			n, _ := g.Node(r.Target)
			if seen[r.Location.StartByte] != "" {
				t.Fatal("shadowed receiver leaked", r)
			}
			seen[r.Location.StartByte] = n.QualifiedName
		}
	}
	if seen[first] != "B.run" || seen[last] != "A.run" {
		t.Fatal(seen)
	}
}

func TestDestructuringPropertyDoesNotBindLocalName(t *testing.T) {
	source := "function entry(input:any){const {target:local}=input; const target=1;return target}"
	g, _, err := codegraph.Analyze(context.Background(), "pattern", []codegraph.Document{{Path: "a.ts", Content: []byte(source)}}, codegraph.Options{})
	if err != nil {
		t.Fatal(err)
	}
	property := strings.Index(source, "target:")
	for _, r := range g.Relations() {
		if r.Kind == codegraph.Reads && r.Location.StartByte == property {
			t.Fatal("property bound as local variable", r)
		}
	}
	localized := false
	for _, d := range g.Report().Gaps() {
		if d.Code == "dynamic_reference" && d.Reason == "dynamic_receiver" && d.Location.StartByte == property {
			localized = true
		}
	}
	if !localized {
		t.Fatal("missing local property evidence gap")
	}
}

// +case=A nested signature cannot contribute a second binding for the
// outer array that supplies a generic argument and a callback receiver.
// +link=component://docs/frontend/typescript.md#可见性与类型关系
func TestTypeScriptSignatureParameterScope(t *testing.T) {
	const model = `export class Item {save(){}}
export class Other {save(){}}
export interface Base<V>{item:V}
export interface Row extends Base<Item>{}`
	const api = `export interface Menu<T> {rows:readonly T[]; render:(row:T)=>void}
export function choose<T>(menu:Menu<T>) {}`
	const head = `import {Row,Other} from "../model/items"
import {choose} from "../api/list"
export function run(owner: `
	const body = `, rows:readonly Row[]) {
  choose({rows, render:row=>row.item.save()})
  return rows.map(row=>row.item.save())
}`
	for _, tc := range []struct{ name, pattern string }{
		{"method", `{read(rows:Other[]):void}`},
		{"function", `(rows:Other[])=>void`},
		{"call", `{(rows:Other[]):void}`},
		{"construct", `{new(rows:Other[]):Other}`},
		{"constructor type", `new(rows:Other[])=>Other`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkModelCalls(t, model, api, head+tc.pattern+body, []string{"Item.save", "Item.save"})
		})
	}
}

// +case=The name in an index signature neither reads nor shadows a value.
// +link=component://docs/frontend/typescript.md#可见性与类型关系
func TestTypeScriptIndexParameterScope(t *testing.T) {
	const src = `export interface Table { [key: string]: number }
export function read(key: string, table: Table) { return table[key] }`
	for _, file := range []string{"app.ts", "app.tsx"} {
		g, r, err := codegraph.Analyze(t.Context(), "index", []codegraph.Document{{Path: file, Content: []byte(src)}}, codegraph.Options{Level: analysis.O2, Admission: codegraph.AnalysisAdmission()})
		if err != nil {
			t.Fatal(err)
		}
		at := strings.Index(src, "key")
		for _, d := range r.Gaps() {
			if d.Location.StartByte == at {
				t.Fatalf("%s unexpected diagnostic on index name: %+v", file, d)
			}
		}
		for _, rel := range g.Relations() {
			if rel.Location.StartByte == at && rel.Kind == codegraph.Reads {
				t.Fatalf("%s index parameter read: %+v", file, rel)
			}
		}
	}
}
