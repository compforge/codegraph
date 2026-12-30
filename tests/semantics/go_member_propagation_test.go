package semantics_test

import (
	"context"
	"strings"
	"testing"

	"github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

func TestGoMemberTypePropagation(t *testing.T) {
	for _, tc := range []struct{ name, setup, expr, suffix, target string }{
		{"chain", "", "box.Child.Name", "", "Leaf.Name"},
		{"assigned-chain", "child:=box.Child;", "child.Name", "", "Leaf.Name"},
		{"slice-index", "", "box.Items[0].Name", "", "Leaf.Name"},
		{"slice-view", "", "box.Items[:][0].Name", "", "Leaf.Name"},
		{"map-index", "", "box.Table[Leaf{}].Name", "", "Leaf.Name"},
		{"make", "items:=make([]Leaf,2);", "items[0].Name", "", "Leaf.Name"},
		{"append", "items:=append(box.Items,Leaf{});", "items[0].Name", "", "Leaf.Name"},
		{"range-value", "for _,item:=range box.Items {", "item.Name", "}", "Leaf.Name"},
		{"range-map-key", "for item:=range box.Table {", "item.Name", "}", "Leaf.Name"},
		{"range-map-value", "for _,item:=range box.Table {", "item.Name", "}", "Leaf.Name"},
		{"range-channel", "for item:=range box.Stream {", "item.Name", "}", "Leaf.Name"},
		{"range-array-index", "for index:=range box.Items {", "index.Name", "}", ""},
		{"named-container", "var items Items; for _,item:=range items {", "item.Name", "}", "Leaf.Name"},
		{"nested-range", "for _,items:=range box.Matrix { for _,item:=range items {", "item.Name", "}}", "Leaf.Name"},
		{"assertion", "", "unknown.(Leaf).Name", "", "Leaf.Name"},
		{"comma-ok-assertion", "item,ok:=unknown.(Leaf);_=ok;", "item.Name", "", "Leaf.Name"},
		{"comma-ok-map", "item,ok:=box.Table[Leaf{}];_=ok;", "item.Name", "", "Leaf.Name"},
		{"cyclic-assignment", "node:=Node{};node=node.Next;", "node.Next.Next.Name", "", "Node.Name"},
		{"cyclic-type", "var items Cycle;", "items[0].Name", "", ""},
		{"declared-return", "", "Make().Name", "", "Leaf.Name"},
		{"receive-gap", "var stream Stream;", "(<-stream).Special", "", ""},
		{"generic-type", "", "Generic[int].Work", "", "Generic.Work"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := `package app
 const Name=1
 type Leaf struct{Name int}
 type Node struct{Name int;Next *Node}
 type Box struct{Child *Leaf;Items []Leaf;Table map[Leaf]Leaf;Stream chan Leaf;Matrix [][]Leaf}
 type Items []Leaf
 type Cycle Other
 type Other Cycle
 type Stream chan Leaf
 func (Stream) Special(){}
 type Generic[T any] struct{}
 func (Generic[T]) Work(){}
 func Make() Leaf{return Leaf{}}
 func Entry(box *Box,unknown any){ ` + tc.setup + ` _ = ` + tc.expr + `; ` + tc.suffix + ` }
 `
			g, _, err := codegraph.Analyze(context.Background(), "propagation", []codegraph.Document{{Path: "app.go", Content: []byte(source)}}, codegraph.Options{})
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
					t.Fatalf("wrong propagation: %+v", row)
				}
			}
			if tc.target != "" {
				if count != 1 {
					t.Fatalf("edges=%d report=%+v", count, g.Report())
				}
			} else {
				if count != 0 {
					t.Fatal("unknown type guessed a target")
				}
				gap := false
				for _, d := range g.Report().Gaps() {
					if d.Code == "unresolved_reference" && d.Location.StartByte == start {
						gap = true
					}
				}
				if !gap {
					t.Fatal("unresolved propagation lost its local diagnostic")
				}
			}
		})
	}
}

func TestGoMemberPropagationDeclarationContext(t *testing.T) {
	ctx := context.Background()
	source := `package app
 import lib "example.org/middle"
 import typed "example.org/decoy"
 var decoy typed.Leaf
 func Entry(box *lib.Box){ _ = box.Items[0].Name; _ = box.Child.Name }
 `
	docs := []codegraph.Document{
		{Path: "app.go", Content: []byte(source)},
		{Path: "middle/type.go", Content: []byte("package middle; import typed \"example.org/end\"; type Box struct{ Items []typed.Leaf; Child *typed.Leaf }")},
		{Path: "decoy/type.go", Content: []byte("package decoy; type Leaf struct{Name string}")},
	}
	g, _, err := buildTestBuilder(ctx, "context", docs, codegraph.Options{ModulePath: "example.org"})
	if err != nil {
		t.Fatal(err)
	}
	check := func(want int) {
		t.Helper()
		count := 0
		for _, row := range query(t, g.Result(), `MATCH (:Function {name:'Entry'})-[r:reads]->(target:Field {name:'Name'}) RETURN r,target`, nil) {
			count++
			if row["target"].(codegraph.Node).Location.Path != "end/type.go" {
				t.Fatalf("used the caller's import namespace: %+v", row)
			}
		}
		if count != want {
			t.Fatalf("name edges=%d want=%d", count, want)
		}
	}
	check(0)
	if err = g.AddDocuments(ctx, codegraph.Document{Path: "end/type.go", Content: []byte("package end; type Leaf struct{Name int}")}); err != nil {
		t.Fatal(err)
	}
	if _, err = g.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	check(2)
}

func TestGoMemberPropagationBudget(t *testing.T) {
	ctx := context.Background()
	doc := codegraph.Document{Path: "app.go", Content: []byte("package app;type Leaf struct{Value int};type Box struct{Item Leaf};func Entry(b Box){_=b.Item.Value}")}
	full, _, err := codegraph.Analyze(ctx, "full", []codegraph.Document{doc}, codegraph.Options{})
	if err != nil {
		t.Fatal(err)
	}
	limited, err := codegraph.NewBatch("limited", codegraph.Options{Resources: codegraph.ResourcePolicy{MaxRelations: len(full.Relations()) - 1}})
	if err != nil {
		t.Fatal(err)
	}
	if err = limited.AddDocuments(ctx, doc); err != nil {
		t.Fatal(err)
	}
	if _, err = limited.Wait(ctx); err == nil || len(limited.Result().Nodes()) != 0 {
		t.Fatalf("propagation exceeded atomic relation budget: %v", err)
	}
}

func TestGoGenericMethodExpressionAcrossFiles(t *testing.T) {
	docs := []codegraph.Document{
		{Path: "use.go", Content: []byte("package app; import lib \"example.org/lib\";func Entry(){_=Local[int].Work;_=lib.Generic[int].Work}")},
		{Path: "local.go", Content: []byte("package app;type Local[T any] struct{};func(Local[T]) Work(){}")},
		{Path: "lib/type.go", Content: []byte("package lib;type Generic[T any] struct{};func(Generic[T]) Work(){}")},
	}
	g, _, err := codegraph.Analyze(context.Background(), "generic", docs, codegraph.Options{ModulePath: "example.org"})
	if err != nil {
		t.Fatal(err)
	}
	rows := query(t, g, `MATCH (:Function {name:'Entry'})-[r:reads]->(target:Method {name:'Work'}) RETURN r,target`, nil)
	if len(rows) != 2 {
		t.Fatal(rows, g.Report())
	}
	for _, row := range rows {
		if row["r"].(codegraph.Relation).Confidence != codegraph.Constrained {
			t.Fatal(row)
		}
	}
}

// +case=The same field declaration projects independent receiver arguments,
// including arguments forwarded through aliases, embedding and containers.
// +link=component://docs/frontend/go.md#语言能力与限制
func TestGoGenericFieldProjection(t *testing.T) {
	const use = `package app
import (
 "example.org/box"
 v "example.org/model"
 "example.org/factory"
)
func Entry(p box.Pair[v.Row,v.Note], q *box.Pair[v.Note,v.Row], b box.Box[v.Note]) {
 p.Item.Save()
 q.Item.Save()
 b.Item.Save()
 b.Sub.Item.Save()
 b.Entries[0].Save()
 b.Values["key"].Save()
 b.Meta.Value.Save()
 factory.Make().Item.Save()
 _ = q.Item.Label
 b.Extra.Value.Save()
}`
	docs := []codegraph.Document{
		{Path: "app/use.go", Content: []byte(use)},
		{Path: "box/types.go", Content: []byte(`package box
type Pair[A,B any] struct{Item B}
type Items[T any] []T
type Box[T any] struct{
 Pair[int,T]
 Sub Pair[int,T]
 Entries Items[T]
 Values map[string]T
 Meta, Extra struct{Value T}
}`)},
		{Path: "factory/load.go", Content: []byte(`package factory
import ("example.org/box"; v "example.org/other")
type Pick = box.Pair[int,v.Note]
func Make() Pick {panic("unused")}`)},
		{Path: "model/types.go", Content: []byte(`package model
type Note struct{}
func(Note) Save(){}
type Row struct{ Label string }
func(*Row) Save(){}`)},
		{Path: "other/note.go", Content: []byte("package other; type Note struct{}; func(Note) Save(){}")},
	}
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		t.Run(string(level), func(t *testing.T) {
			g, r, err := codegraph.Analyze(t.Context(), "generic", docs, codegraph.Options{Level: level, ModulePath: "example.org", Admission: codegraph.AnalysisAdmission()})
			if err != nil {
				t.Fatal(err)
			}
			nested := map[int]string{14: "Box.Meta.Value", 17: "Box.Extra.Value"}
			const note = "model/types.go Note.Save"
			want := map[int]string{8: note, 9: "model/types.go Row.Save", 10: note, 11: note, 12: note, 13: note, 14: note, 15: "other/note.go Note.Save", 16: "model/types.go Row.Label", 17: note}
			for _, edge := range g.Relations() {
				if edge.Kind != codegraph.Calls && edge.Kind != codegraph.Reads {
					continue
				}
				target, _ := g.Node(edge.Target)
				if edge.Kind == codegraph.Reads && target.Name == "Value" {
					if target.QualifiedName != nested[edge.Location.Line] || target.Location.Path != "box/types.go" {
						t.Errorf("nested field: %+v", target)
					}
					delete(nested, edge.Location.Line)
				}
				if target.Name != "Save" && target.Name != "Label" {
					continue
				}
				line := edge.Location.Line
				if got := target.Location.Path + " " + target.QualifiedName; got != want[line] || edge.Confidence != codegraph.Constrained || edge.Location.Path != "app/use.go" {
					t.Errorf("line %d: got %s (%s), want %s", line, got, edge.Confidence, want[line])
				}
				delete(want, line)
			}
			if len(want) > 0 || len(nested) != 0 {
				t.Fatalf("missing %v, nested reads %v, diagnostics %v", want, nested, r.Gaps())
			}
		})
	}
}

// +case=An unknown sibling must not erase a known slot. A missing argument,
// ambiguous promotion or a non-addressable map value cannot prove a method.
func TestGoGenericFieldSelectionLimits(t *testing.T) {
	const source = `package app
type Row struct{}
func (*Row) Save(){}
type Pair[A,B any] struct{Item B}
type Left struct{Pair[int,Row]}
type Right struct{Pair[int,Row]}
type Both struct{Left; Right}
type Box[T any] struct{Values map[string]T}
func Entry(p Pair[Missing,Row], q Pair[Row,Missing], r Pair[Row], b Both, m Box[Row], ptr Box[*Row]){
 p.Item.Save()
 q.Item.Save()
 r.Item.Save()
 b.Item.Save()
 m.Values["key"].Save()
 ptr.Values["key"].Save()
}`
	g, r, err := codegraph.Analyze(t.Context(), "limits", []codegraph.Document{{Path: "a.go", Content: []byte(source)}}, codegraph.Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := map[int]bool{10: true, 15: true}
	for _, edge := range g.Relations() {
		if edge.Kind == codegraph.Calls {
			target, _ := g.Node(edge.Target)
			if !want[edge.Location.Line] || target.QualifiedName != "Row.Save" {
				t.Errorf("unexpected call at %d to %s", edge.Location.Line, target.QualifiedName)
			}
			delete(want, edge.Location.Line)
		}
	}
	if len(want) > 0 {
		t.Fatalf("missing %v, diagnostics %v", want, r.Gaps())
	}
}
