package semantics_test

import (
	"context"
	"testing"

	"github.com/compforge/codegraph"
)

func TestExplicitTypeRelations(t *testing.T) {
	for _, tc := range []struct {
		path, source        string
		extends, implements int
	}{
		{"main.go", `package app; type Base interface{Run()}; type Child interface{Base}; type Box struct{};func (Box) Run(){}`, 1, 2},
		{"main.py", "class Base: pass\nclass Other: pass\nclass Child(Base, Other): pass\n", 2, 0},
		{"main.js", "class Base {}\nclass Child extends Base {}", 1, 0},
		{"main.ts", "interface Base {}\ninterface Other {}\ninterface Child extends Base, Other {}\nclass Parent {}\nclass Box extends Parent implements Base, Other {}", 3, 2},
		{"main.tsx", "interface Base {}\nclass Box implements Base {}", 0, 1},
	} {
		t.Run(tc.path, func(t *testing.T) {
			g, report, err := codegraph.Build(context.Background(), "type-relations", []codegraph.Document{{Path: tc.path, Content: []byte(tc.source)}}, codegraph.Options{})
			if err != nil {
				t.Fatal(err)
			}
			counts := map[codegraph.RelationKind]int{}
			for _, r := range g.Relations() {
				if r.Kind == codegraph.Extends || r.Kind == codegraph.Implements {
					source, _ := g.Node(r.Source)
					if source.Kind == codegraph.Method {
						continue
					}
					counts[r.Kind]++
					if tc.path != "main.go" && r.Confidence != codegraph.Exact {
						t.Fatal(r)
					}
				}
			}
			if counts[codegraph.Extends] != tc.extends || counts[codegraph.Implements] != tc.implements {
				t.Fatal(counts, report)
			}
		})
	}
}

func TestImportedTypeRelationsAndIncrementalBinding(t *testing.T) {
	for _, tc := range []struct {
		path, source, basePath, base string
		confidence                   codegraph.Confidence
	}{
		{"app.go", `package app; import "example.org/lib"; type Child interface{lib.Base}`, "lib/base.go", `package lib;type Base interface{Run()}`, codegraph.Exact},
		{"app.py", "from base import Base as Parent\nclass Child(Parent): pass\n", "base.py", "class Base: pass\n", codegraph.Constrained},
		{"app.ts", "import {Parent} from './barrel';class Child extends Parent {}", "barrel.ts", "export {Base as Parent} from './base'", codegraph.Exact},
	} {
		t.Run(tc.path, func(t *testing.T) {
			g, report, err := buildTestBuilder(context.Background(), "types", []codegraph.Document{{Path: tc.path, Content: []byte(tc.source)}}, codegraph.Options{ModulePath: "example.org"})
			if err != nil || !hasDiagnostic(report, "unresolved_type_relation") {
				t.Fatal(report, err)
			}
			docs := []codegraph.Document{{Path: tc.basePath, Content: []byte(tc.base)}}
			if tc.path == "app.ts" {
				docs = append(docs, codegraph.Document{Path: "base.ts", Content: []byte("export class Base {}")})
			}
			if err = g.AddDocuments(context.Background(), docs...); err != nil {
				t.Fatal(err)
			}
			report, err = g.Wait(context.Background())
			if err != nil || hasDiagnostic(report, "unresolved_type_relation") {
				t.Fatal(report, err)
			}
			count := 0
			for _, r := range g.Result().Relations() {
				if r.Kind == codegraph.Extends {
					count++
					if r.Confidence != tc.confidence {
						t.Fatal(r)
					}
				}
			}
			if count != 1 {
				t.Fatal(g.Result().Relations())
			}
		})
	}
}

func TestTypeRelationGapsAndDetachedFacts(t *testing.T) {
	g, report, err := buildTestBuilder(context.Background(), "gaps", []codegraph.Document{{Path: "main.py", Content: []byte("class Base: pass\nclass Child(factory(Base)): pass\nclass Missing(Unknown): pass\n")}}, codegraph.Options{})
	if err != nil || !hasDiagnostic(report, "unsupported_type_relation") || !hasDiagnostic(report, "unresolved_type_relation") {
		t.Fatal(report, err)
	}
	for _, r := range g.Result().Relations() {
		if r.Kind == codegraph.Extends {
			t.Fatal(r)
		}
	}
	doc := codegraph.Document{Path: "types.ts", Content: []byte("interface Base {}\nclass Box implements Base {}")}
	facts, err := g.Extract(context.Background(), doc)
	if err != nil || len(facts.TypeRelations) != 1 {
		t.Fatal(facts, err)
	}
	r := facts.TypeRelations[0]
	if facts.Declarations[r.Owner].Name != "Box" || r.Kind != codegraph.Implements || r.Location.StartByte == 0 {
		t.Fatal(r)
	}
	facts.TypeRelations[0].Name = "mutated"
	again, err := g.Extract(context.Background(), doc)
	if err != nil || again.TypeRelations[0].Name != "Base" {
		t.Fatal(again, err)
	}
}

// +case=`A same-name method with a different parameter type cannot satisfy the interface.`
func TestGoMethodSetCandidates(t *testing.T) {
	checkContracts(t, []codegraph.Document{
		{Path: "types.go", Content: []byte(`package app;type I interface{Run(int)};type Empty interface{};type Embedded interface{I};type A struct{};type B struct{};type C struct{A}`)},
		{Path: "methods.go", Content: []byte(`package app;func (*A) Run(string){};func (B) Stop(){}`)},
		{Path: "other/types.go", Content: []byte(`package other;type I interface{Run()}`)},
	}, nil)
}

func checkContracts(t *testing.T, docs []codegraph.Document, want map[string]string) {
	t.Helper()
	g, _, err := codegraph.Build(context.Background(), "contracts", docs, codegraph.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range g.Relations() {
		if r.Kind != codegraph.Implements && r.Kind != codegraph.Overrides {
			continue
		}
		a, _ := g.Node(r.Source)
		b, _ := g.Node(r.Target)
		if a.Kind == codegraph.Class || a.Kind == codegraph.Interface {
			continue
		}
		key := a.QualifiedName + " " + string(r.Kind) + " " + b.QualifiedName
		basis, ok := want[key]
		if !ok || !r.Kind.IsDependency() || r.Confidence != codegraph.Constrained || len(r.Evidence) != 1 ||
			r.Evidence[0].Basis != basis || r.Evidence[0].Location == nil || r.Evidence[0].Location.Path != b.Location.Path ||
			r.Location.Path != a.Location.Path || (a.Kind == codegraph.Method && b.Kind != codegraph.Method) {
			t.Errorf("unexpected %s: %s %+v", key, r.Confidence, r.Evidence)
		}
		delete(want, key)
	}
	if len(want) != 0 {
		t.Errorf("missing %v", want)
	}
}

func TestGoMethodContracts(t *testing.T) {
	checkContracts(t, []codegraph.Document{
		{Path: "store.go", Content: []byte(`package app
type Store interface { Fetch(key string, opts ...int) (string, error); Close() }
type Cache struct{}
type Bad struct{}
type Wrong struct{}
type Partial struct{}
type Local struct{}
type Reader interface { Read() byte }
func (Local) Read() uint8 {return 0}
`)},
		{Path: "methods.go", Content: []byte(`package app
func (*Cache) Fetch(k string, flags ...int) (v string, err error) {return}
func (Cache) Close() {}
func (Bad) Fetch(string, ...int) (int,error) {return 0,nil}
func (Bad) Close() {}
func (Wrong) Fetch(string, int) (string,error) {return "",nil}
func (Wrong) Close() {}
func (Partial) Fetch(string, ...int) (string,error) {return "",nil}
`)},
		{Path: "methods_test.go", Content: []byte("package app; func (Partial) Close(){}")},
	}, map[string]string{
		"Cache implements Store":             "pointer_method_set",
		"Cache.Fetch implements Store.Fetch": "method_signature",
		"Cache.Close implements Store.Close": "method_signature",
		"Local implements Reader":            "value_method_set",
		"Local.Read implements Reader.Read":  "method_signature",
	})
}

func TestGoNamedMethodTypes(t *testing.T) {
	checkContracts(t, []codegraph.Document{{Path: "a.go", Content: []byte(`package app
type Key string
type Other string
type Reader interface { Get(Key) string }
type uint8 string
type Bytes interface { Byte() byte }
type Shadowed struct{}
func (Shadowed) Byte() uint8 {return ""}
type Match struct{}
func (Match) Get(Key) string {return ""}
type Wrong struct{}
func (Wrong) Get(Other) string {return ""}
`)}}, map[string]string{"Match implements Reader": "value_method_set", "Match.Get implements Reader.Get": "method_signature"})
}

func TestGoUnresolvedMethodTypesStaySpeculative(t *testing.T) {
	g, _, err := codegraph.Build(context.Background(), "unknown", []codegraph.Document{{Path: "a.go", Content: []byte(`package app
type Sink interface { Write(Missing) }
type T struct{}
func (T) Write(Missing) {}
`)}}, codegraph.Options{})
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, r := range g.Relations() {
		if r.Kind != codegraph.Implements {
			continue
		}
		count++
		from, _ := g.Node(r.Source)
		if from.Name != "T" || r.Confidence != codegraph.Speculative || r.Evidence[0].Basis != "method_name_set" {
			t.Fatal(r)
		}
	}
	if count != 1 {
		t.Fatal(count)
	}
}

func TestTypeScriptMethodContracts(t *testing.T) {
	for _, file := range []string{"app.ts", "app.tsx"} {
		t.Run(file, func(t *testing.T) {
			checkContracts(t, []codegraph.Document{
				{Path: "base.ts", Content: []byte(`export interface Store { fetch(key: string): string }
export interface Extended extends Store {}
export class Base { constructor() {} getValue(): number {return 1} }
export class Mid extends Base {}`)},
				{Path: file, Content: []byte(`import { Mid, Extended } from "./base";
class Child extends Mid implements Extended {
  constructor(){super()}
  override getValue(): number {return 2}
  fetch(key: string): string {return key}
}
class Bad extends Mid implements Extended {
  getValue(x: string): string {return x}
  fetch(key: number): number {return key}
}
class Other { fetch(key: string): string {return key} }`)},
			}, map[string]string{
				"Child.getValue overrides Base.getValue": "base_method",
				"Child.fetch implements Store.fetch":     "interface_method",
			})
		})
	}
}

func TestTypeScriptNearestContract(t *testing.T) {
	checkContracts(t, []codegraph.Document{{Path: "a.ts", Content: []byte(`class Root { run(): void {} }
class Mid extends Root { run(): void {} }
class Leaf extends Mid { run(): void {} }
class Parent { read(x:string):string; read(x:number):number; read(x:any){return x} }
class Overloads extends Parent { read(x:any){return x} }
class A extends B { cycle(){} }
class B extends A {}
class Private { #hidden(){} }
class Secret extends Private { #hidden(){} }
`)}}, map[string]string{"Mid.run overrides Root.run": "base_method", "Leaf.run overrides Mid.run": "base_method"})
}

func TestTypeRelationsGenericsNamespaceAndShadowing(t *testing.T) {
	for _, tc := range []struct {
		path, source, dependency string
		count                    int
	}{
		{"app.ts", `import * as lib from './base';class Child extends lib.Base<string> implements lib.Contract {}`, `export class Base<T> {} export interface Contract {}`, 2},
		// +case=Interface heritage retains the qualified type and its arguments.
		// +link=component://docs/frontend/typescript.md#sdk-与语法节点
		{"app.ts", `import type * as lib from './base';interface Child extends lib.Base<string> {}`, `export interface Base<T> {}`, 1},
		{"app.py", "import base as lib\nclass Child(lib.Base): pass\n", "class Base: pass\n", 1},
		{"app.js", `class Base {} function make(Base) { class Child extends Base {} }`, "", 0},
		// A parameter shadows a value used by extends, but not an interface used by implements.
		{"app.ts", `interface Base {} function make(Base:any) { class Child implements Base {} }`, "", 1},
		{"app.ts", `class Base {} function make(Base:any) { class Child extends Base {} }`, "", 0},
		{"app.ts", `import type {Base} from './base'; class Child extends Base {}`, `export class Base {}`, 0},
	} {
		t.Run(tc.path+tc.source[:8], func(t *testing.T) {
			dep := "base.ts"
			if tc.path == "app.py" {
				dep = "base.py"
			}
			docs := []codegraph.Document{{Path: tc.path, Content: []byte(tc.source)}}
			if tc.dependency != "" {
				docs = append(docs, codegraph.Document{Path: dep, Content: []byte(tc.dependency)})
			}
			g, report, err := codegraph.Build(context.Background(), "types", docs, codegraph.Options{})
			if err != nil {
				t.Fatal(err)
			}
			count := 0
			for _, r := range g.Relations() {
				if r.Kind == codegraph.Extends || r.Kind == codegraph.Implements {
					count++
					if tc.path == "app.ts" && r.Kind == codegraph.Extends {
						if text := tc.source[r.Location.StartByte:r.Location.EndByte]; text != "lib.Base<string>" {
							t.Fatalf("extends range = %q", text)
						}
					}
				}
			}
			if count != tc.count {
				t.Fatal(g.Relations(), report)
			}
		})
	}
}

func TestTypeRelationBudgetRollback(t *testing.T) {
	g, _, err := buildTestBuilder(context.Background(), "budget", []codegraph.Document{{Path: "base.ts", Content: []byte("export class Base {}")}}, codegraph.Options{Resources: codegraph.ResourcePolicy{MaxRelations: 9}})
	if err != nil {
		t.Fatal(err)
	}
	before := len(g.Result().Nodes())
	if err = g.AddDocuments(context.Background(), codegraph.Document{Path: "child.ts", Content: []byte("import {Base} from './base';class Child extends Base {}")}); err != nil {
		t.Fatal(err)
	}
	if _, err = g.Wait(context.Background()); err == nil {
		t.Fatal("expected relation budget failure")
	}
	if len(g.Result().Nodes()) != before {
		t.Fatal("failed batch published", g.Result().Nodes())
	}
}

func TestNestedTypeRelationOwner(t *testing.T) {
	g, report, err := codegraph.Build(context.Background(), "nested", []codegraph.Document{{Path: "main.py", Content: []byte("class Outer:\n    class Base: pass\n    class Child(Base): pass\n")}}, codegraph.Options{})
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, r := range g.Relations() {
		if r.Kind == codegraph.Extends {
			count++
			a, _ := g.Node(r.Source)
			b, _ := g.Node(r.Target)
			if a.QualifiedName != "Outer.Child" || b.QualifiedName != "Outer.Base" {
				t.Fatal(a, b, r)
			}
		}
	}
	if count != 1 {
		t.Fatal(g.Relations(), report)
	}
}

// +case=An embedded requirement belongs to its original declaration, as
// does a promoted implementation, even when one uses an imported alias.
// +link=component://docs/frontend/go.md#语言能力与限制
func TestGoSDKMethodSets(t *testing.T) {
	checkContracts(t, []codegraph.Document{
		{Path: "go.mod", Content: []byte("module example.org/app\n")},
		{Path: "domain/key.go", Content: []byte("package domain;type Key string")},
		{Path: "app/store.go", Content: []byte(`package app
 import d "example.org/app/domain"
 type Alias=d.Key
 type Required interface{Read(map[string][]*Alias)}
 type Store interface{Required}
 type Empty interface{}
 type Constraint interface{~int;Required}
 type Generic[T any] interface{Read(T)}
 type StillMissing interface{Unavailable;Required}
 `)},
		{Path: "app/workers.go", Content: []byte(`package app
 import "example.org/app/domain"
 type Base struct{}
 func(*Base) Read(map[string][]*domain.Key){}
 type Outer struct{*Base}
 type Wrong struct{}
 func(Wrong) Read(map[string][]domain.Key){}
 type Other[T any] struct{}
 func(Other[T]) Read(map[string][]*domain.Key){}
 var Unrelated Missing
 `)},
	}, map[string]string{
		"Base implements Required":           "pointer_method_set",
		"Base implements Store":              "pointer_method_set",
		"Outer implements Required":          "value_method_set",
		"Outer implements Store":             "value_method_set",
		"Base.Read implements Required.Read": "method_signature",
	})
}

func TestGoSDKPartialMethodMismatch(t *testing.T) {
	checkContracts(t, []codegraph.Document{{Path: "app.go", Content: []byte(`package app
 type I interface{Save([]Missing,int)}
 type A struct{};func(A)Save([]Missing,string){}
 type B struct{};func(B)Save([]Missing){}
 type C struct{};func(C)Save([]Missing,...int){}
 type D struct{};func(D)Save(map[int]Missing,int){}
 type J interface{Put(map[int]Missing)}
 type E struct{};func(E)Put(map[string]Missing){}
 `)}}, nil)
}

// +case=An applied heritage signature and a method's own type parameters
// are independent. Inferred returns and same-spelling local types can disagree.
func TestTypeScriptAppliedContracts(t *testing.T) {
	checkContracts(t, []codegraph.Document{
		{Path: "api/base.ts", Content: []byte(`type ID=string
export interface Sink<T> { take(x:T):T; map<X>(x:X):X; read():number; save(x:ID):void }
export class Base<T>{ run(x:T):T{return x} private hide(){} static make(){} }
export class Mid<T> extends Base<T[]> {}`)},
		{Path: "app/use.tsx", Content: []byte(`import * as api from '../api/base'
type ID=number
class Impl extends api.Mid<string> implements api.Sink<string> {
    take(x:string){return x}
    map<Y>(x:Y){return x}
    read(){return 'wrong'}
    save(x:ID){}
    override run(x:string[]){return x}
    hide(){}
    make(){}
}`)},
	}, map[string]string{
		"Impl.take implements Sink.take": "interface_method",
		"Impl.map implements Sink.map":   "interface_method",
		"Impl.run overrides Base.run":    "base_method",
	})
}

// +case=Only the signature using the missing type changes after supplementation.
func TestTypeScriptContractSupplement(t *testing.T) {
	for _, level := range []codegraph.AnalysisLevel{codegraph.O1, codegraph.O2} {
		docs := []codegraph.Document{
			{Path: "api/sink.ts", Content: []byte("export interface Sink<T>{ take(x:{value:T}):void; ok():number }")},
			{Path: "app/use.tsx", Content: []byte("import type {Row} from '../api/row';import {Sink} from '../api/sink';class Impl implements Sink<Row>{ take(x:{value:string}){} ok(){return 0} }")},
		}
		opts := codegraph.Options{Level: level, Admission: codegraph.AnalysisAdmission()}
		b, report, err := buildTestBuilder(t.Context(), "contracts", docs, opts)
		if err != nil || len(report.Gaps()) == 0 {
			t.Fatal(err, report)
		}
		check := func(g *codegraph.Graph, complete bool) {
			t.Helper()
			want := map[string]string{"Impl": "Sink", "Impl.ok": "Sink.ok"}
			if complete {
				want["Impl.take"] = "Sink.take"
			}
			for _, e := range g.Relations() {
				if e.Kind != codegraph.Implements {
					continue
				}
				a, _ := g.Node(e.Source)
				target, _ := g.Node(e.Target)
				if want[a.QualifiedName] != target.QualifiedName {
					t.Fatalf("%s complete=%v: %s -> %s", level, complete, a.QualifiedName, target.QualifiedName)
				}
				delete(want, a.QualifiedName)
				if a.Kind == codegraph.Method {
					if e.Confidence != codegraph.Constrained || len(e.Evidence) != 1 || e.Evidence[0].Basis != "interface_method" ||
						a.NameLocation == nil || e.Location != *a.NameLocation || target.NameLocation == nil || e.Evidence[0].Location == nil || *e.Evidence[0].Location != *target.NameLocation {
						t.Fatal(e)
					}
					checkDependencyEvidence(t, g, e.ID)
				} else if e.Confidence != codegraph.Exact {
					t.Fatal(e)
				}
			}
			if len(want) > 0 {
				t.Fatalf("%s complete=%v missing %v", level, complete, want)
			}
		}
		check(b.Result(), false)
		row := codegraph.Document{Path: "api/row.ts", Content: []byte("export type Row=string")}
		if _, err = addDocumentsSync(b, t.Context(), row); err != nil {
			t.Fatal(err)
		}
		check(b.Result(), true)
		fresh, _, err := codegraph.Build(t.Context(), "contracts", append(docs, row), opts)
		if err != nil {
			t.Fatal(err)
		}
		check(fresh, true)
	}
}
