package semantics_test

import (
	"context"
	"testing"

	"github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=Selector lookup stops at the shallowest depth before checking pointer receiver eligibility.
// +link=component://docs/frontend/README.md
func TestGoPromotedMethods(t *testing.T) {
	for _, tc := range []struct{ name, expr, want string }{
		{"value", "v.Get()", "Base.Get"},
		{"defined-pointer", "named.Get()", ""},
		{"named-array", "array[0].Set()", "Base.Set"},
		{"temporary-array", "Array{}[0].Set()", ""},
		{"temporary-slice", "[]Box{}[0].Set()", "Base.Set"},
		{"variable", "v.Set()", "Base.Set"},
		{"temporary", "Make().Set()", ""},
		{"temporary-value", "Make().Get()", "Base.Get"},
		{"temporary-pointer", "Ptr().Set()", "Base.Set"},
		{"literal", "Box{}.Set()", ""},
		{"pointer-literal", "(&Box{}).Set()", "Base.Set"},
		{"pointer-embedding", "Wrapper{}.Set()", "Base.Set"},
		{"alias-pointer", "Indirect{}.Set()", "Base.Set"},
		{"outer-pointer", "p.Set()", "Base.Set"},
		{"assigned", "funcValue.Set()", "Base.Set"},
		{"method-expression", "Box.Set(v)", ""},
		{"pointer-expression", "(*Box).Set(p)", "Base.Set"},
		{"value-expression", "Box.Get(v)", "Base.Get"},
		{"shadow", "Shadow{}.Get()", "Shadow.Get"},
		{"blocked", "Blocked{}.Get()", ""},
		{"blocked-addressable", "b.Get()", "Blocked.Get"},
		{"field", "Field{}.Get()", ""},
		{"diamond", "Diamond{}.Get()", ""},
		{"conflict", "Mixed{}.Get()", ""},
		{"method-field", "Collision{}.Get()", ""},
		{"defined", "Defined{}.Get()", "Base.Get"},
		{"cycle", "Cycle{}.Get()", "Base.Get"},
		{"slice", "items[0].Set()", "Base.Set"},
		{"map", "byID[0].Set()", ""},
		{"map-pointer", "ptrs[0].Set()", "Base.Set"},
		{"field-addressable", "holder.Box.Set()", "Base.Set"},
		{"field-not-addressable", "Holder{}.Box.Set()", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := `package app
 type Base struct{}
 func (Base) Get(){}
 func (*Base) Set(){}
 type Box struct{Base}
 type Named *Box
 type Array [1]Box
 type Wrapper struct{*Base}
 type Alias = *Base
 type Indirect struct{Alias}
 type Shadow struct{Box}
 func (Shadow) Get(){}
 type Blocked struct{Base}
 func (*Blocked) Get(){}
 type Field struct{Box; Get func()}
 type Right struct{*Base}
 type Diamond struct{Box; Right}
 type Mixed struct{Base; Shadow; Other}
 type Other struct{}
 func (Other) Get(){}
 type Collision struct{Base; Field}
 type Defined Box
 type Cycle struct{*Cycle; Box}
 type Holder struct{Box}
 func Make()Box{return Box{}}
 func Ptr()*Box{return nil}
 func Entry(v Box,p *Box,named Named,array Array,b Blocked,items []Box,byID map[int]Box,ptrs map[int]*Box,holder Holder){
  funcValue:=Make(); _=funcValue
  ` + tc.expr + `
 }
 `
			g, report, err := codegraph.Analyze(context.Background(), "promotion", []codegraph.Document{{Path: "app.go", Content: []byte(source)}}, codegraph.Options{})
			if err != nil {
				t.Fatal(err)
			}
			rows := query(t, g, `MATCH (:Function {name:'Entry'})-[r:calls]->(m:Method) RETURN r,m`, nil)
			if tc.want == "" {
				if len(rows) != 0 || !hasDiagnostic(report, "dynamic_call") {
					t.Fatalf("unexpected method binding or missing gap for %s: %v", tc.expr, rows)
				}
				return
			}
			if len(rows) != 1 || rows[0]["m"].(codegraph.Node).QualifiedName != tc.want || rows[0]["r"].(codegraph.Relation).Confidence != codegraph.Constrained {
				t.Fatalf("%s should bind %s, got %v", tc.expr, tc.want, rows)
			}
		})
	}
}

// +case=Promoted calls and method values use the declaration's result type and package visibility.
func TestGoPromotedMethodResults(t *testing.T) {
	docs := []codegraph.Document{
		{Path: "base/base.go", Content: []byte(`package base
 type Result struct{ Name string }
 type Base struct{}
 func (Base) Lookup() Result { return Result{} }
 func (Base) hidden() {}
 `)},
		{Path: "box/box.go", Content: []byte(`package box
 import b "example.org/base"
 type Box struct{ b.Base }
 type Export = Box
 `)},
		{Path: "app.go", Content: []byte(`package app
 import "example.org/box"
 func Entry(v *box.Export) {
  _=v.Lookup().Name
  fn:=v.Lookup
  _=fn().Name
  v.hidden()
 }
 `)},
	}
	g, _, err := codegraph.Analyze(context.Background(), "method-results", docs, codegraph.Options{ModulePath: "example.org"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		relation, target string
		count            int
	}{
		{"calls", "Base.Lookup", 2}, {"reads", "Base.Lookup", 1}, {"reads", "Result.Name", 2}, {"calls", "Base.hidden", 0},
	} {
		rows := query(t, g, `MATCH (:Function {name:'Entry'})-[r:`+tc.relation+`]->(m) RETURN r,m`, nil)
		count := 0
		for _, row := range rows {
			m := row["m"].(codegraph.Node)
			if m.QualifiedName == tc.target && m.Location.Path == "base/base.go" {
				count++
			}
		}
		if count != tc.count {
			t.Errorf("%s %s got %d want %d", tc.relation, tc.target, count, tc.count)
		}
	}
}

// +case=Package binding resolves method expressions whose receiver type lives in another document.
func TestGoPromotedMethodExpressionsAcrossFiles(t *testing.T) {
	docs := []codegraph.Document{
		{Path: "box.go", Content: []byte(`package app
 type Box struct { Base }
 type Base struct { Name string }
 func (Base) Copy() Base {return Base{}}
 func (*Base) Reset() {}
 `)},
		{Path: "entry.go", Content: []byte(`package app
 func Entry(b Box) {
  _=Box.Copy(b).Name
  (*Box).Reset(&b)
  _=Box.Copy
  _=(*Box).Reset
  _=Box.Reset
 }
 `)},
	}
	g, _, err := codegraph.Analyze(context.Background(), "expressions", docs, codegraph.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"calls", "reads"} {
		names := map[string]int{}
		for _, row := range query(t, g, `MATCH (:Function {name:'Entry'})-[r:`+kind+`]->(m) RETURN m`, nil) {
			names[row["m"].(codegraph.Node).QualifiedName]++
		}
		if names["Base.Copy"] != 1 || names["Base.Reset"] != 1 || kind == "reads" && names["Base.Name"] != 1 {
			t.Fatal(kind, names)
		}
	}
}

// +case=Keep speculative candidates for unknown variables, but never replace an external receiver with a local namesake.
func TestGoMethodFallbackNeedsUnknownReceiver(t *testing.T) {
	docs := []codegraph.Document{
		{Path: "go.mod", Content: []byte("module example.org/app\n")},
		{Path: "app.go", Content: []byte(`package app
 import "os"
 type Local struct{}
 func (Local) Close(){}
 func Entry(){
  f, _ := os.Open("input")
  f.Close()
  x := unknown()
  x.Close()
 }
 `)},
	}
	g, _, err := codegraph.Analyze(context.Background(), "fallback", docs, codegraph.Options{})
	if err != nil {
		t.Fatal(err)
	}
	rows := query(t, g, `MATCH (:Function {name:'Entry'})-[r:calls]->(:Method {name:'Close'}) RETURN r`, nil)
	if len(rows) != 1 {
		t.Fatal(rows)
	}
	edge := rows[0]["r"].(codegraph.Relation)
	if edge.Confidence != codegraph.Speculative || edge.Location.Line != 9 {
		t.Fatal(edge)
	}
}

// +case=An invalid projection blocks speculative calls at that use only.
// A missing operand still allows speculation, and a legal receive binds.
// +link=component://docs/frontend/go.md#go-成员选择
func TestGoRejectedProjectionFallback(t *testing.T) {
	const src = `package app
type T struct{}; func(T) Save(){}
type Item struct{}; func(Item) Save(){}
type Sender chan<- Item
func Stream[T any]() chan<- T {panic(0)}
func Use(s Sender, ch chan Item){
 var stream Factory = Stream[Item]; load:=stream
 bad:=<-load(); bad.Save()
 named:=<-s; named.Save()
 indexed:=ch[0]; indexed.Save()
 other:=<-unknown(); other.Save()
 good:=<-ch; good.Save()
}`
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		g, r, err := codegraph.Analyze(t.Context(), "projection", []codegraph.Document{{Path: "app.go", Content: []byte(src)}}, codegraph.Options{Level: level, Admission: codegraph.AnalysisAdmission()})
		if err != nil {
			t.Fatal(err)
		}
		gaps := map[int]bool{8: true, 9: true, 10: true}
		for _, d := range r.Gaps() {
			if d.Code == "dynamic_call" {
				delete(gaps, d.Location.Line)
			}
		}
		var unknown, valid int
		for _, e := range g.Relations() {
			if e.Kind != codegraph.Calls {
				continue
			}
			n, _ := g.Node(e.Target)
			if n.Name != "Save" {
				continue
			}
			switch {
			case e.Location.Line == 11 && e.Confidence == codegraph.Speculative:
				unknown++
			case e.Location.Line == 12 && e.Confidence == codegraph.Constrained && n.QualifiedName == "Item.Save":
				valid++
			default:
				t.Fatal(level, e, n)
			}
		}
		if len(gaps) > 0 || unknown == 0 || valid != 1 {
			t.Fatal(level, gaps, unknown, valid, r.Gaps())
		}
	}
}
