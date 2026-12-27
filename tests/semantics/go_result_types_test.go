package semantics_test

import (
	"context"
	"strings"
	"testing"

	"github.com/compforge/codegraph"
)

func TestGoDeclaredResultTypes(t *testing.T) {
	for _, tc := range []struct{ name, setup, expr, target string }{
		{"function", "", "Make().Name", "Leaf.Name"},
		{"assigned", "item:=Make();", "item.Name", "Leaf.Name"},
		{"method", "", "box.Make().Name", "Leaf.Name"},
		{"interface", "", "api.Make().Name", "Leaf.Name"},
		{"function-field", "", "box.Factory().Name", "Leaf.Name"},
		{"function-alias", "factory:=Make;", "factory().Name", "Leaf.Name"},
		{"method-value", "factory:=box.Make;", "factory().Name", "Leaf.Name"},
		{"typed-callback", "", "callback().Name", "Leaf.Name"},
		{"shadowed-function", "var Make func()Other;", "Make().Name", "Other.Name"},
		{"named-callback", "var factory Factory;", "factory().Name", "Leaf.Name"},
		{"asserted-callback", "factory:=unknown.(func() Leaf);", "factory().Name", "Leaf.Name"},
		{"literal", "", "func() Leaf{return Leaf{}}().Name", "Leaf.Name"},
		{"returned-callback", "", "Provider()().Name", "Leaf.Name"},
		{"tuple-first", "first,second:=Pair();_=second;", "first.Name", "Other.Name"},
		{"tuple-second", "first,second:=Pair();_=first;", "second.Name", "Leaf.Name"},
		{"blank-first", "_,second:=Pair();", "second.Name", "Leaf.Name"},
		{"var-tuple", "var first,second=Pair();_=first;", "second.Name", "Leaf.Name"},
		{"separate-rhs", "first,second:=OtherMake(),Make();_=first;", "second.Name", "Leaf.Name"},
		{"grouped-results", "_,second:=Grouped();", "second.Name", "Leaf.Name"},
		{"tuple-reassign", "first,second:=Pair();first,second=Pair();_=first;", "second.Name", "Leaf.Name"},
		{"method-tuple", "_,second:=box.Pair();", "second.Name", "Leaf.Name"},
		{"result-container", "", "List()[0].Name", "Leaf.Name"},
		{"result-member", "", "NewBox().Child.Name", "Leaf.Name"},
		{"recursive-function", "", "Recursive().Name", "Leaf.Name"},
		{"conversion", "", "Leaf(Leaf{}).Name", "Leaf.Name"},
		{"unknown-function", "", "Missing().Name", ""},
		{"generic-substitution", "", "Identity[Leaf](Leaf{}).Name", "Leaf.Name"},
		{"inferred-type-argument", "", "Identity(Other{}).Name", "Other.Name"},
		{"missing-slot", "_,second:=Make();", "second.Name", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := `package app
 const Name=1
 type Leaf struct{Name int}
 type Other struct{Name string}
 type Box struct{Child Leaf;Factory func()Leaf}
 type API interface{Make() Leaf}
 type Factory func()Leaf
 func Make()Leaf{return Leaf{}}
 func OtherMake()Other{return Other{}}
 func Pair()(Other,Leaf){return Other{},Leaf{}}
 func Grouped()(a,b Leaf){return}
 func List()[]Leaf{return nil}
 func NewBox()*Box{return nil}
 func Recursive()Leaf{return Recursive()}
 func Provider()func()Leaf{return Make}
 func Identity[T any](x T)T{return x}
 func(b Box)Make()Leaf{return Leaf{}}
 func(b Box)Pair()(Other,Leaf){return Pair()}
 func Entry(box Box,api API,callback func()Leaf,unknown any){ ` + tc.setup + ` _ = ` + tc.expr + ` }
 `
			g, _, err := codegraph.Build(context.Background(), "results", []codegraph.Document{{Path: "app.go", Content: []byte(source)}}, codegraph.Options{})
			if err != nil {
				t.Fatal(err)
			}
			start := strings.LastIndex(source, tc.expr) + strings.LastIndex(tc.expr, ".") + 1
			count := 0
			for _, row := range query(t, g, `MATCH (source)-[r:reads]->(target) WHERE source.kind <> 'Reference' RETURN r,target`, nil) {
				e, n := row["r"].(codegraph.Relation), row["target"].(codegraph.Node)
				if e.Location.StartByte != start {
					continue
				}
				count++
				if n.QualifiedName != tc.target || e.Confidence != codegraph.Constrained {
					t.Fatalf("wrong result binding: %+v", row)
				}
			}
			if tc.target != "" {
				if count != 1 {
					t.Fatalf("result edges=%d: %+v", count, g.Report())
				}
			} else {
				if count != 0 {
					t.Fatal("unknown result guessed a target")
				}
				gap := false
				for _, d := range g.Report().Diagnostics {
					if d.Code == "unresolved_reference" && d.Location.StartByte == start {
						gap = true
					}
				}
				if !gap {
					t.Fatal("unknown result lost local diagnostic")
				}
			}
		})
	}
}

func TestGoResultTypeCallTargets(t *testing.T) {
	source := `package app
 type Leaf struct{}
 func(Leaf)Run(){}
 type Other struct{}
 func(Other)Run(){}
 type Box struct{Child Leaf; Factory func()Leaf}
 func Make()Leaf{return Leaf{}}
 func Pair()(Other,Leaf){return Other{},Leaf{}}
 func Entry(box Box){Make().Run();_,item:=Pair();item.Run();box.Child.Run();box.Factory().Run()}
 `
	g, _, err := codegraph.Build(context.Background(), "result-calls", []codegraph.Document{{Path: "app.go", Content: []byte(source)}}, codegraph.Options{})
	if err != nil {
		t.Fatal(err)
	}
	rows := query(t, g, `MATCH (:Function {name:'Entry'})-[r:calls]->(target:Method {name:'Run'}) RETURN r,target`, nil)
	if len(rows) != 4 {
		t.Fatal(rows, g.Report())
	}
	for _, row := range rows {
		if row["target"].(codegraph.Node).QualifiedName != "Leaf.Run" || row["r"].(codegraph.Relation).Confidence != codegraph.Constrained {
			t.Fatal(row)
		}
	}
	limited, err := codegraph.NewBuilder("result-budget", codegraph.Options{MaxRelations: len(g.Relations()) - 1})
	if err != nil {
		t.Fatal(err)
	}
	if err = limited.AddDocuments(context.Background(), codegraph.Document{Path: "app.go", Content: []byte(source)}); err != nil {
		t.Fatal(err)
	}
	if _, err = limited.Wait(context.Background()); err == nil || len(limited.Result().Nodes()) != 0 {
		t.Fatalf("result propagation must preserve atomic budget: %v", err)
	}
}

func TestGoResultTypeDeclarationContext(t *testing.T) {
	ctx := context.Background()
	source := `package app;import lib "example.org/factory";import types "example.org/decoy";var decoy types.Leaf;func Entry(){_=lib.Make().Name}`
	g, _, err := buildTestBuilder(ctx, "context", []codegraph.Document{
		{Path: "app.go", Content: []byte(source)},
		{Path: "factory/make.go", Content: []byte("package factory;import types \"example.org/model\";func Make()*types.Leaf{return nil}")},
		{Path: "decoy/type.go", Content: []byte("package decoy;type Leaf struct{Name string}")},
	}, codegraph.Options{ModulePath: "example.org"})
	if err != nil {
		t.Fatal(err)
	}
	check := func(want int) {
		t.Helper()
		rows := query(t, g.Result(), `MATCH (:Function {name:'Entry'})-[r:reads]->(target:Field {name:'Name'}) RETURN target`, nil)
		if len(rows) != want {
			t.Fatal(rows)
		}
		for _, row := range rows {
			if row["target"].(codegraph.Node).Location.Path != "model/type.go" {
				t.Fatal(row)
			}
		}
	}
	check(0)
	if err = g.AddDocuments(ctx, codegraph.Document{Path: "model/type.go", Content: []byte("package model;type Leaf struct{Name int}")}); err != nil {
		t.Fatal(err)
	}
	if _, err = g.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	check(1)
}

// +case=A callable's written result stays local while its source is
// missing. Admitting that source adds the method without losing local edges.
// +link=component://docs/frontend/go.md#go-成员选择
func TestGoTypedMethodValuePartialCompilation(t *testing.T) {
	const src = `package app
import ("vendor.example/sdk"; "example.org/model")
func Use(ext sdk.Client) {
 var original func() model.Local = ext.Open
 load := (original)
 original().Save()
 _ = load().Name
 load().Missing()
}`
	for _, level := range []codegraph.AnalysisLevel{codegraph.O1, codegraph.O2} {
		b, _, err := buildTestBuilder(t.Context(), "typed", []codegraph.Document{
			{Path: "app/use.go", Content: []byte(src)},
			{Path: "model/model.go", Content: []byte("package model; type Local struct{Name string};func(Local) Save(){}")},
		}, codegraph.Options{Level: level, ModulePath: "example.org", Admission: codegraph.AnalysisAdmission()})
		if err != nil {
			t.Fatal(err)
		}
		check := func(loaded bool) {
			t.Helper()
			g := b.Result()
			want := map[string]string{"calls Local.Save": "model/model.go", "reads Local.Name": "model/model.go"}
			var open bool
			for _, edge := range g.Relations() {
				if edge.Location.Path != "app/use.go" || edge.Kind != codegraph.Calls && edge.Kind != codegraph.Reads {
					continue
				}
				n, _ := g.Node(edge.Target)
				if n.Location.Path == "sdk/client.go" && n.QualifiedName == "Client.Open" {
					if edge.Confidence != codegraph.Constrained {
						t.Fatal(level, edge)
					}
					checkDependencyEvidence(t, g, edge.ID)
					open = open || edge.Kind == codegraph.Calls
					continue
				}
				key := string(edge.Kind) + " " + n.QualifiedName
				if want[key] != n.Location.Path || edge.Confidence != codegraph.Constrained {
					t.Fatal(level, edge, n)
				}
				checkDependencyEvidence(t, g, edge.ID)
				delete(want, key)
			}
			if len(want) != 0 || loaded != open {
				t.Fatalf("%s loaded=%v missing=%v Open=%v", level, loaded, want, open)
			}
			gaps := g.Report().Diagnostics
			if len(gaps) != 1 || gaps[0].Code != "dynamic_call" || gaps[0].Location.Line != 8 {
				t.Fatal(level, gaps)
			}
		}
		check(false)
		_, err = addDocumentsSync(b, t.Context(),
			codegraph.Document{Path: "sdk/go.mod", Content: []byte("module vendor.example/sdk\n")},
			codegraph.Document{Path: "sdk/client.go", Content: []byte(`package sdk; import "example.org/model"; type Client struct{};func(Client) Open() model.Local {panic(0)}`)})
		if err != nil {
			t.Fatal(err)
		}
		check(true)
	}
}

// +case=An absent function type does not erase the instantiated signature
// of its initializer. Adding the declaration clears only the type gap.
// +link=component://docs/frontend/go.md#go-成员选择
func TestGoPartialCallableSignatures(t *testing.T) {
	const src = `package app
import ("example.org/factory"; "example.org/model")
func Use(c factory.Client[model.Local]) {
 var original Factory = SOURCE
 load := (original)
 _, item := load()
 item.Save()
 _ = item.Name
 item.Missing()
}`
	for _, source := range []string{"factory.Open", "c.Open", "c.Callback"} {
		for _, level := range []codegraph.AnalysisLevel{codegraph.O1, codegraph.O2} {
			b, _, err := buildTestBuilder(t.Context(), "signature", []codegraph.Document{
				{Path: "app/use.go", Content: []byte(strings.Replace(src, "SOURCE", source, 1))},
				{Path: "factory/client.go", Content: []byte(`package factory
import "example.org/model"
type Client[T any] struct{ Callback func()(int,*T) }
func (Client[T]) Open()(int,*T){panic(0)}
func Open()(int,*model.Local){panic(0)}`)},
				{Path: "model/item.go", Content: []byte("package model; type Local struct{Name string}; func(*Local) Save(){}")},
			}, codegraph.Options{Level: level, ModulePath: "example.org", Admission: codegraph.AnalysisAdmission()})
			if err != nil {
				t.Fatal(err)
			}
			check := func(loaded bool) {
				t.Helper()
				g := b.Result()
				want := map[string]bool{"calls Local.Save": true, "reads Local.Name": true}
				for _, edge := range g.Relations() {
					if edge.Location.Path != "app/use.go" || edge.Kind != codegraph.Calls && edge.Kind != codegraph.Reads {
						continue
					}
					n, _ := g.Node(edge.Target)
					if n.Location.Path != "model/item.go" {
						continue
					}
					key := string(edge.Kind) + " " + n.QualifiedName
					if !want[key] || edge.Confidence != codegraph.Constrained {
						t.Fatal(source, level, edge, n)
					}
					checkDependencyEvidence(t, g, edge.ID)
					delete(want, key)
				}
				gaps := g.Report().Diagnostics
				var missingType, missingMember bool
				for _, gap := range gaps {
					if gap.Location.Path != "app/use.go" {
						continue
					}
					switch gap.Location.Line {
					case 4:
						missingType = gap.Code == "unresolved_reference" && gap.Message == "Factory"
					case 6:
						// A field signature does not establish the callback target.
						if source != "c.Callback" || gap.Code != "dynamic_call" {
							t.Fatal(source, level, gap)
						}
					case 9:
						missingMember = gap.Code == "dynamic_call"
					default:
						t.Fatal(source, level, gap)
					}
				}
				if len(want) != 0 || missingType == loaded || !missingMember {
					t.Fatalf("%s %s loaded=%v missing=%v gaps=%+v", source, level, loaded, want, gaps)
				}
			}
			check(false)
			_, err = addDocumentsSync(b, t.Context(), codegraph.Document{Path: "app/alias.go", Content: []byte(`package app; import "example.org/model"; type Factory func()(int,*model.Local)`)})
			if err != nil {
				t.Fatal(err)
			}
			check(true)
		}
	}
}

// +case=The SDK instance is attached to the function identifier. A
// missing alias must not lose the key and value declarations of its result.
// +link=component://docs/frontend/go.md#go-成员选择
func TestGoInstantiatedFunctionResults(t *testing.T) {
	const src = `package app
import ("example.org/factory"; "example.org/key"; "example.org/model")
func Use(){
 var f Factory = factory.Open[key.ID, model.Item]
 load := (f)
 _, groups := load()
 for k, items := range groups {
  k.Check()
  items[0].Save()
  _ = items[0].Name
  items[0].Missing()
 }
}`
	for _, level := range []codegraph.AnalysisLevel{codegraph.O1, codegraph.O2} {
		b, _, err := buildTestBuilder(t.Context(), "instances", []codegraph.Document{
			{Path: "app/use.go", Content: []byte(src)},
			{Path: "factory/open.go", Content: []byte("package factory; func Open[K comparable,T any]() (int,map[K][]*T) {panic(0)}")},
			{Path: "key/id.go", Content: []byte("package key; type ID int; func(ID) Check(){}")},
			{Path: "model/item.go", Content: []byte("package model; type Item struct{Name string}; func(*Item) Save(){}")},
		}, codegraph.Options{ModulePath: "example.org", Level: level, Admission: codegraph.AnalysisAdmission()})
		if err != nil {
			t.Fatal(err)
		}
		check := func(loaded bool) {
			t.Helper()
			g := b.Result()
			want := map[string]string{"calls ID.Check": "key/id.go", "calls Item.Save": "model/item.go", "reads Item.Name": "model/item.go"}
			for _, e := range g.Relations() {
				if e.Location.Path != "app/use.go" || e.Location.Line < 8 || e.Kind != codegraph.Reads && e.Kind != codegraph.Calls {
					continue
				}
				n, _ := g.Node(e.Target)
				key := string(e.Kind) + " " + n.QualifiedName
				if want[key] != n.Location.Path || e.Confidence != codegraph.Constrained {
					t.Fatal(level, loaded, e, n)
				}
				checkDependencyEvidence(t, g, e.ID)
				delete(want, key)
			}
			var absent, missing bool
			for _, d := range g.Report().Diagnostics {
				if d.Location.Path != "app/use.go" {
					continue
				}
				switch d.Location.Line {
				case 4:
					absent = d.Code == "unresolved_reference" && d.Message == "Factory"
				case 11:
					missing = d.Code == "dynamic_call"
				default:
					t.Fatal(level, loaded, d)
				}
			}
			if len(want) > 0 || absent == loaded || !missing {
				t.Fatalf("%s loaded=%v missing=%v diagnostics=%+v", level, loaded, want, g.Report().Diagnostics)
			}
		}
		check(false)
		_, err = addDocumentsSync(b, t.Context(), codegraph.Document{Path: "app/types.go", Content: []byte(`package app; import ("example.org/key";"example.org/model"); type Factory func()(int,map[key.ID][]*model.Item)`)})
		if err != nil {
			t.Fatal(err)
		}
		check(true)
	}
}

// +case=Receiving from a generic function result uses the instantiated
// element type. A same-package namesake must not supply the call target.
// +link=component://docs/frontend/go.md#go-成员选择
func TestGoInstantiatedChannelResult(t *testing.T) {
	const src = `package app
import "example.org/model"
type T struct{}
func(T) Save(){}
func Stream[T any]() <-chan *T {panic(0)}
func Use(){
 var stream Factory = Stream[model.Item]
 v := <-stream()
 v.Save()
}`
	for _, level := range []codegraph.AnalysisLevel{codegraph.O1, codegraph.O2} {
		g, _, err := codegraph.Build(t.Context(), "receive", []codegraph.Document{
			{Path: "app/use.go", Content: []byte(src)},
			{Path: "model/item.go", Content: []byte("package model; type Item struct{}; func(*Item) Save(){}")},
		}, codegraph.Options{Level: level, ModulePath: "example.org", Admission: codegraph.AnalysisAdmission()})
		if err != nil {
			t.Fatal(err)
		}
		var hits int
		for _, e := range g.Relations() {
			if e.Kind != codegraph.Calls || e.Location.Path != "app/use.go" || e.Location.Line != 9 {
				continue
			}
			n, _ := g.Node(e.Target)
			if n.QualifiedName != "Item.Save" || n.Location.Path != "model/item.go" || e.Confidence != codegraph.Constrained {
				t.Fatal(level, e, n)
			}
			checkDependencyEvidence(t, g, e.ID)
			hits++
		}
		if hits != 1 {
			t.Fatal(level, hits, g.Report().Diagnostics)
		}
	}
}

// +case=Each map component keeps its own SDK evidence. Missing branches
// can still use a concrete declaration in the factory's import scope.
// +link=component://docs/frontend/go.md#go-成员选择
func TestGoPartialMapComponents(t *testing.T) {
	for _, tc := range []struct{ result, use, owner string }{
		{"map[any]*T", "for _, x := range load(){ x.Save(); _=x.Name }", "Item"},
		{"map[*T]any", "for x := range load(){ x.Save(); _=x.Name }", "Item"},
		{"map[string]map[Unknown]*T", `for _, x := range load()["a"]{ x.Save(); _=x.Name }`, "Item"},
		{"map[int]m.Box[m.Item]", "x:=load()[0]; x.Save(); _=x.Name", "Box"},
		{"Boxes", "x:=load()[0]; x.Save(); _=x.Name", "Box"},
		{"[]Keys[T]", "for x:=range load()[0]{ x.Save(); _=x.Name }", "Box"},
	} {
		for _, level := range []codegraph.AnalysisLevel{codegraph.O1, codegraph.O2} {
			src := `package app
import "example.org/model"
func Use(){ var load Factory = Open[model.Item]
` + tc.use + "}"
			decl := `package app; import m "example.org/model"; func Open[T any]() ` + tc.result + ` { panic(0) }`
			g, _, err := codegraph.Build(t.Context(), "partial-map", []codegraph.Document{
				{Path: "app/use.go", Content: []byte(src)},
				{Path: "app/open.go", Content: []byte(decl)},
				{Path: "app/aliases.go", Content: []byte(`package app; import b "example.org/model"; type Boxes = map[int]b.Box[b.Item]; type Keys[A any] = map[b.Box[A]]int`)},
				{Path: "model/item.go", Content: []byte("package model; type Item struct{Name string};func(*Item) Save(){};type Box[A any] struct{Name string};func(Box[A]) Save(){}")},
			}, codegraph.Options{Level: level, ModulePath: "example.org", Admission: codegraph.AnalysisAdmission()})
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]bool{"calls " + tc.owner + ".Save": true, "reads " + tc.owner + ".Name": true}
			for _, e := range g.Relations() {
				if e.Location.Path != "app/use.go" || e.Location.Line != 4 || e.Kind != codegraph.Calls && e.Kind != codegraph.Reads {
					continue
				}
				n, _ := g.Node(e.Target)
				if n.QualifiedName == "Open" && e.Kind == codegraph.Calls {
					continue
				}
				key := string(e.Kind) + " " + n.QualifiedName
				if !want[key] || n.Location.Path != "model/item.go" || e.Confidence != codegraph.Constrained {
					t.Fatal(level, tc.result, e, n)
				}
				checkDependencyEvidence(t, g, e.ID)
				delete(want, key)
			}
			if len(want) != 0 {
				t.Fatal(level, tc.result, want, g.Report().Diagnostics)
			}
		}
	}
}

// +case=An applied argument may live in a third package, independently of
// the generic result and factory. Hidden fields must stay package-local.
// +link=component://docs/frontend/go.md#go-成员选择
func TestGoAppliedResultArguments(t *testing.T) {
	const src = `package app
import ("example.org/model"; "example.org/factory")
func Use(){
 var load Factory = factory.Open[model.Item]
 x:=load()[0].Value
 x.Public.Save()
 _=x.Public.Name
 x.hidden.Save()
}`
	for _, level := range []codegraph.AnalysisLevel{codegraph.O1, codegraph.O2} {
		g, r, err := codegraph.Build(t.Context(), "applied", []codegraph.Document{
			{Path: "app/use.go", Content: []byte(src)},
			{Path: "factory/open.go", Content: []byte(`package factory
import "example.org/holder"
type Results[T any] = map[int]holder.Pair[any,*struct{Public *T; hidden *T}]
func Open[T any]() Results[T]{panic(0)}`)},
			{Path: "holder/pair.go", Content: []byte("package holder; type Pair[K,V any] struct{ Key K; Value V }")},
			{Path: "model/item.go", Content: []byte("package model; type Item struct{Name string}; func(*Item) Save(){}")},
		}, codegraph.Options{Level: level, ModulePath: "example.org", Admission: codegraph.AnalysisAdmission()})
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]string{"reads Pair.Value": "holder/pair.go", "calls Item.Save": "model/item.go", "reads Item.Name": "model/item.go"}
		for _, e := range g.Relations() {
			if e.Location.Path != "app/use.go" || e.Location.Line < 5 || e.Kind != codegraph.Calls && e.Kind != codegraph.Reads {
				continue
			}
			n, _ := g.Node(e.Target)
			if n.QualifiedName == "Open" {
				continue
			}
			key := string(e.Kind) + " " + n.QualifiedName
			if e.Location.Line == 8 || want[key] != n.Location.Path || e.Confidence != codegraph.Constrained {
				t.Fatal(level, e, n)
			}
			checkDependencyEvidence(t, g, e.ID)
			delete(want, key)
		}
		if len(want) != 0 {
			t.Fatal(level, want, r.Diagnostics)
		}
	}
}

// +case=The missing sibling remains a diagnostic until it is supplied.
// Admitting it preserves dependencies obtained from the other argument.
// +link=component://docs/frontend/go.md#go-成员选择
func TestGoIncompleteApplication(t *testing.T) {
	const factory = `package factory
import . "example.org/model"
type Pair[K,V any] struct{ Value V }
type Row[T any] = Pair[Missing,*T]
func Open[A,B any]() Row[B]{panic(0)}
type Client[A,B any] struct{
 Field func() Row[B]
 Checked func() struct{ Extra any; Value *Item }
}
func(*Client[X,Y]) Method() Row[Y]{panic(0)}
type Mid[X,Y any] struct{ *Client[Y,X] }
type Outer[X,Y any] struct{ Mid[X,Y] }
type Defined[X,Y any] Client[Y,X]
type Layer[X,Y any] Defined[X,Y]
type Wrapper[X,Y any] struct{ *Layer[X,Y] }
type Loader[A,B any] interface{ Load() Row[B] }
type Source[X,Y any] interface{ Loader[Y,X] }`
	const imported = `package app
import ("example.org/factory";"example.org/model")
func use(c *factory.Client[int,model.Item], outer *factory.Outer[model.Item,model.Other], w factory.Wrapper[model.Item,model.Other], s factory.Source[model.Item,model.Other]){
`
	const samePackage = `package factory
import "example.org/model"
func use(c *Client[int,model.Item]){
`
	// +case=Promoted fields bind the embedded type's reordered arguments.
	// A test-only caller retains its bindings when production adds a selector.
	// +link=component://docs/frontend/go.md#不完整的泛型结果
	for _, tc := range []struct{ path, header, callee string }{
		{"app/use.go", imported, "factory.Open[int,model.Item]"},
		{"app/use.go", imported, "c.Method"},
		{"app/use.go", imported, "c.Field"},
		{"app/use.go", imported, "outer.Field"},
		{"app/use.go", imported, "outer.Method"},
		{"app/use.go", imported, "w.Field"},
		{"app/use.go", imported, "w.Checked"},
		{"app/use.go", imported, "s.Load"},
		{"factory/use_test.go", samePackage, "Open[int,model.Item]"},
		{"factory/use_test.go", samePackage, "c.Method"},
	} {
		for _, level := range []codegraph.AnalysisLevel{codegraph.O1, codegraph.O2} {
			src := tc.header + ` var original Factory = ` + tc.callee + `
 load:=original
 x:=load().Value
 x.Save()
 _=x.Name
}`
			b, _, err := buildTestBuilder(t.Context(), "incomplete", []codegraph.Document{
				{Path: tc.path, Content: []byte(src)},
				{Path: "factory/open.go", Content: []byte(factory)},
				{Path: "model/item.go", Content: []byte("package model;type Item struct{Name string};func(*Item)Save(){};type Other struct{Name string};func(*Other)Save(){}")},
			}, codegraph.Options{Level: level, ModulePath: "example.org", Admission: codegraph.AnalysisAdmission()})
			if err != nil {
				t.Fatal(err)
			}
			check := func(loaded bool) {
				t.Helper()
				g := b.Result()
				want := map[string]bool{"calls Item.Save": true, "reads Item.Name": true}
				for _, e := range g.Relations() {
					if e.Location.Path != tc.path || e.Location.Line < 7 || e.Kind != codegraph.Calls && e.Kind != codegraph.Reads {
						continue
					}
					n, _ := g.Node(e.Target)
					key := string(e.Kind) + " " + n.QualifiedName
					if !want[key] || n.Location.Path != "model/item.go" || e.Confidence != codegraph.Constrained {
						t.Fatal(level, tc.callee, loaded, e, n)
					}
					checkDependencyEvidence(t, g, e.ID)
					delete(want, key)
				}
				missing := false
				for _, d := range g.Report().Diagnostics {
					if d.Location.Path == "factory/open.go" && d.Message == "Missing" && d.Code == "unresolved_reference" {
						missing = true
					}
					if d.Location.Path == tc.path && d.Location.Line >= 7 {
						t.Fatal(level, tc.callee, loaded, d)
					}
				}
				if len(want) > 0 || missing == loaded {
					t.Fatal(level, tc.callee, loaded, want, g.Report().Diagnostics)
				}
			}
			check(false)
			if tc.header == samePackage {
				if _, err = addDocumentsSync(b, t.Context(), codegraph.Document{Path: "factory/extra.go", Content: []byte("package factory;func extra(c Client[int,int]){_=c.Field}")}); err != nil {
					t.Fatal(err)
				}
				check(false)
			}
			if _, err = addDocumentsSync(b, t.Context(), codegraph.Document{Path: "factory/key.go", Content: []byte("package factory;type Missing string")}); err != nil {
				t.Fatal(err)
			}
			check(true)
		}
	}
}

// +case=A field from an unavailable external package keeps the import
// scope of its declaration. A local namesake cannot supply the target.
// +link=component://docs/frontend/go.md#go-成员选择
func TestGoPartialFieldOrigin(t *testing.T) {
	const src = `package app
import ("example.org/factory";"example.org/model")
type Decoy struct{}
func(Decoy) Send(){}
func use(){
 var load Factory = factory.Open[model.Item]
 x:=load()
 q:=x.Remote
 q.Send()
 _=q.Name
 x.Local.Save()
}`
	for _, level := range []codegraph.AnalysisLevel{codegraph.O1, codegraph.O2} {
		g, r, err := codegraph.Build(t.Context(), "partial-fields", []codegraph.Document{
			{Path: "app/use.go", Content: []byte(src)},
			{Path: "factory/open.go", Content: []byte(`package factory;import svc "vendor.example/sdk";func Open[T any]() *struct{Remote svc.Item;Local *T}{panic(0)}`)},
			{Path: "model/item.go", Content: []byte("package model;type Item struct{};func(*Item) Save(){}")},
		}, codegraph.Options{Level: level, ModulePath: "example.org", Admission: codegraph.AnalysisAdmission()})
		if err != nil {
			t.Fatal(err)
		}
		hits := 0
		for _, e := range g.Relations() {
			if e.Location.Path != "app/use.go" || e.Kind != codegraph.Calls || e.Location.Line < 9 {
				continue
			}
			n, _ := g.Node(e.Target)
			if e.Location.Line != 11 || n.QualifiedName != "Item.Save" || e.Confidence != codegraph.Constrained {
				t.Fatal(level, e, n)
			}
			checkDependencyEvidence(t, g, e.ID)
			hits++
		}
		for _, d := range r.Diagnostics {
			if d.Location.Path == "app/use.go" && (d.Location.Line == 9 || d.Location.Line == 10) {
				t.Fatal(level, d)
			}
		}
		if hits != 1 {
			t.Fatal(level, hits, r.Diagnostics)
		}
	}
}

// +case=An absent local function type leaves the SDK's original signature
// available, including the defining file's dot import and the second slot.
// +link=component://docs/frontend/go.md#go-成员选择
func TestGoCallableSourceResults(t *testing.T) {
	const factory = `package factory
import . "example.org/model"
type Loader func()(int, *Item)
var Load Loader
func Open()(int, *Item){panic(0)}`
	for _, source := range []string{"factory.Open", "factory.Load", "callback"} {
		for _, level := range []codegraph.AnalysisLevel{codegraph.O1, codegraph.O2} {
			src := `package app
import "example.org/factory"
func use(callback factory.Loader){
 var f Missing = ` + source + `
 load := f
 _, x := load()
 x.Save()
 _=x.Name
}`
			g, _, err := codegraph.Build(t.Context(), "callable", []codegraph.Document{
				{Path: "app/use.go", Content: []byte(src)},
				{Path: "factory/open.go", Content: []byte(factory)},
				{Path: "model/item.go", Content: []byte("package model; type Item struct{Name string};func(*Item)Save(){};type Other struct{Name int};func(*Other)Save(){}")},
			}, codegraph.Options{ModulePath: "example.org", Level: level, Admission: codegraph.AnalysisAdmission()})
			if err != nil {
				t.Fatal(err)
			}
			checkGoResultEdges(t, g, "app/use.go", 7, map[string]string{"calls Item.Save": "model/item.go", "reads Item.Name": "model/item.go"})
		}
	}
}

// +case=Recover one nested argument without losing an SDK-bound sibling.
// A same-package test may be the only caller of the production signature.
// +link=component://docs/frontend/go.md#不完整的泛型结果
func TestGoNestedApplicationResults(t *testing.T) {
	const factory = `package factory
import . "example.org/holder"
type Row[Y any] = Box[*Remote,map[int]Pair[Missing,*Y]]
func Open[Y any]() []Row[Y]{panic(0)}
type Client[Y any] struct{ Load func() []Box[*Remote,map[int]Pair[Missing,*Y]] }`
	for _, source := range []string{"Open[Item]", "c.Load"} {
		for _, level := range []codegraph.AnalysisLevel{codegraph.O1, codegraph.O2} {
			src := `package factory
import . "example.org/model"
func use(c Client[Item]){
 var load Factory = ` + source + `
 row := load()[0]
 x,y := row.Right[1].Value, row.Left
 x.Save()
 _=x.Name
 y.Check()
}`
			b, _, err := buildTestBuilder(t.Context(), "nested", []codegraph.Document{
				{Path: "factory/use_test.go", Content: []byte(src)},
				{Path: "factory/open.go", Content: []byte(factory)},
				{Path: "holder/box.go", Content: []byte("package holder;type Box[L,R any] struct{Left L;Right R};type Pair[K,V any]struct{Value V};type Remote struct{};func(*Remote)Check(){}")},
				{Path: "model/item.go", Content: []byte("package model;type Item struct{Name int};func(*Item)Save(){};type Other struct{Name int};func(*Other)Save(){};func(*Other)Check(){}")},
			}, codegraph.Options{ModulePath: "example.org", Level: level, Admission: codegraph.AnalysisAdmission()})
			if err != nil {
				t.Fatal(err)
			}
			for _, loaded := range []bool{false, true} {
				if loaded {
					if _, err := addDocumentsSync(b, t.Context(), codegraph.Document{Path: "factory/key.go", Content: []byte("package factory;type Missing int")}); err != nil {
						t.Fatal(err)
					}
				}
				checkGoResultEdges(t, b.Result(), "factory/use_test.go", 6, map[string]string{
					"reads Box.Left": "holder/box.go", "reads Box.Right": "holder/box.go", "reads Pair.Value": "holder/box.go",
					"calls Item.Save": "model/item.go", "reads Item.Name": "model/item.go", "calls Remote.Check": "holder/box.go",
				})
				missing := false
				for _, d := range b.Report().Diagnostics {
					if d.Location.Path == "factory/open.go" && d.Code == "unresolved_reference" && d.Message == "Missing" {
						missing = true
					}
				}
				if missing == loaded {
					t.Fatal(source, level, loaded, b.Report().Diagnostics)
				}
			}
		}
	}
}

// +case=Embedding order must not select one conflicting result, or hide
// a usable branch while an alias is missing. Shared fields survive both.
// +link=component://docs/frontend/go.md#不完整的泛型结果
func TestGoMergedInterfaceResults(t *testing.T) {
	const factory = `package factory
import "example.org/model"
type Pair[K,V any] struct{Value V; Common *model.Control}
type Row[T any] = Pair[Missing,*T]
type Left[X,Y any] interface{Load()Row[X]}
type Right[X,Y any] interface{Load()`
	const app = `package app
import("example.org/factory";"example.org/model")
func Use(c factory.Both[model.A,model.B]){
 f:=c.Load; row:=f()
 x:=row.Value; x.Save(); _=x.Name; row.Common.Check()
}`
	for _, tc := range []struct {
		result, right string
		conflict      bool
	}{
		{"Alias[Y]", "Right[B,A]", false},
		{"Row[Y]", "Right[A,B]", true},
	} {
		for _, embed := range []string{"Left[A,B];" + tc.right, tc.right + ";Left[A,B]"} {
			for _, level := range []codegraph.AnalysisLevel{codegraph.O1, codegraph.O2} {
				src := factory + tc.result + "};type Both[A,B any] interface{" + embed + "}"
				b, _, err := buildTestBuilder(t.Context(), "merged", []codegraph.Document{
					{Path: "factory/f.go", Content: []byte(src)},
					{Path: "app/use.go", Content: []byte(app)},
					{Path: "model/m.go", Content: []byte("package model;type A struct{Name string};func(*A)Save(){};type B struct{Name string};func(*B)Save(){};type Control struct{};func(*Control)Check(){}")},
				}, codegraph.Options{ModulePath: "example.org", Level: level, Admission: codegraph.AnalysisAdmission()})
				if err != nil {
					t.Fatal(err)
				}
				for _, extra := range []codegraph.Document{
					{},
					{Path: "factory/missing.go", Content: []byte("package factory;type Missing int")},
					{Path: "factory/alias.go", Content: []byte("package factory;type Alias[T any]=Row[T]")},
				} {
					if extra.Path != "" {
						if _, err := addDocumentsSync(b, t.Context(), extra); err != nil {
							t.Fatal(err)
						}
					}
					want := map[string]string{"reads Pair.Value": "factory/f.go", "reads Pair.Common": "factory/f.go", "calls Control.Check": "model/m.go"}
					if !tc.conflict {
						want["calls A.Save"] = "model/m.go"
						want["reads A.Name"] = "model/m.go"
					}
					if !tc.conflict || extra.Path == "" {
						want["reads Left.Load"] = "factory/f.go"
						want["calls Left.Load"] = "factory/f.go"
						if extra.Path != "factory/missing.go" {
							want["reads Right.Load"] = "factory/f.go"
							want["calls Right.Load"] = "factory/f.go"
						}
					}
					checkGoResultEdges(t, b.Result(), "app/use.go", 4, want)
				}
			}
		}
	}
}

func checkGoResultEdges(t *testing.T, g *codegraph.Graph, path string, line int, want map[string]string) {
	t.Helper()
	for _, e := range g.Relations() {
		if e.Location.Path != path || e.Location.Line < line || e.Kind != codegraph.Calls && e.Kind != codegraph.Reads {
			continue
		}
		n, _ := g.Node(e.Target)
		key := string(e.Kind) + " " + n.QualifiedName
		if want[key] != n.Location.Path || e.Confidence != codegraph.Constrained {
			t.Fatal(e, n)
		}
		checkDependencyEvidence(t, g, e.ID)
		delete(want, key)
	}
	if len(want) != 0 {
		t.Fatal(want, g.Report().Diagnostics)
	}
}
