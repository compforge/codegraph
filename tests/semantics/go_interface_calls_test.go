package semantics_test

import (
	"context"
	"reflect"
	"slices"
	"testing"

	"github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +spec=An observed concrete argument to an interface parameter supplies speculative dispatch candidates across packages.
func TestGoInterfaceArgumentCalls(t *testing.T) {
	for _, tc := range []struct {
		name, argument, setupPath string
		want                      bool
	}{
		{"value", "source{}", "cmd/main.go", true},
		{"pointer", "&source{}", "cmd/main.go", true},
		{"no-injection", "nil", "cmd/main.go", false},
		{"variable-not-yet-tracked", "instance", "cmd/main.go", false},
		{"test-only-injection", "source{}", "cmd/main_test.go", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			docs := []codegraph.Document{
				{Path: "go.mod", Content: []byte("module example.org/app\n")},
				{Path: "observer/observer.go", Content: []byte(`package observer
 type Source interface { Observe(string) string }
 type OtherSource interface { Observe(string) string }
 func Other(source OtherSource) {}
 type Observer struct { source Source }
 func New(unused int, source Source) *Observer { return &Observer{source: source} }
 func (o *Observer) Poll() string { return o.source.Observe("bed") }
`)},
				{Path: "cmd/types.go", Content: []byte(`package main
 var instance = source{}
 type source struct{}
 func (source) Observe(s string) string { return s }
 type unrelated struct{}
 func (unrelated) Observe(s string) string { return s }
`)},
				{Path: tc.setupPath, Content: []byte(`package main
 import "example.org/app/observer"
 func setup() { observer.Other(unrelated{}); observer.New(0, ` + tc.argument + `).Poll() }
`)},
			}
			g, _, err := codegraph.Analyze(context.Background(), "interface-argument", docs, codegraph.Options{})
			if err != nil {
				t.Fatal(err)
			}
			rows := query(t, g, `MATCH (source)-[r:calls]->(target) WHERE source.qualifiedName = 'Observer.Poll' RETURN target,r`, nil)
			found, contract := false, false
			for _, row := range rows {
				target, edge := row["target"].(codegraph.Node), row["r"].(codegraph.Relation)
				if target.QualifiedName == "Source.Observe" {
					contract = true
				}
				if target.QualifiedName == "unrelated.Observe" {
					t.Fatal("unobserved implementation became a call target")
				}
				if target.QualifiedName == "source.Observe" {
					found = true
					if edge.Evidence[0].Location == nil || edge.Evidence[0].Location.Path != tc.setupPath {
						t.Fatalf("missing injection location: %+v", edge)
					}
					if edge.Confidence != codegraph.Speculative || len(edge.Evidence) != 1 || edge.Evidence[0].Basis != "interface_argument" {
						t.Fatalf("unexpected evidence: %+v", edge)
					}
				}
			}
			if !contract || found != tc.want {
				t.Fatalf("contract=%v implementation=%v want=%v; rows=%+v", contract, found, tc.want, rows)
			}
		})
	}
}

// +case=The same embedded declaration serves different instantiated
// interfaces. An injection must agree with the receiver and every method.
// +link=component://docs/frontend/go.md#语言能力与限制
func TestGoSDKInterfaceInjection(t *testing.T) {
	docs := []codegraph.Document{
		{Path: "api/service.go", Content: []byte(`package api
 type Base[T any] interface{Run(T)}
 type Service[T any] interface{Base[T];Close()}
 type Other interface{Base[int]}
 func Accept[T any](v Service[T]){}
 func Poll(s Service[int]){s.Run(0)}
 func Text(s Service[string]){s.Run("")}
 func Independent(s Other){s.Run(0)}
 `)},
		{Path: "api/service_test.go", Content: []byte("package api;func TestPoll(s Service[int]){s.Run(0)};func TestText(s Service[string]){s.Run(\"\")}")},
		{Path: "impl/worker.go", Content: []byte(`package impl
 type Good struct{};func(*Good)Run(int){};func(*Good)Close(){}
 type Worker struct{Good}
 type Wrong struct{};func(Wrong)Run(string){};func(Wrong)Close(){}
 type Missing struct{};func(Missing)Run(int){}
 type Pointer struct{};func(*Pointer)Run(int){};func(*Pointer)Close(){}
 `)},
		{Path: "impl/setup.go", Content: []byte(`package impl
 import "example.org/api"
 func Setup(){api.Accept[int](&Worker{});api.Accept[int](Wrong{});api.Accept[int](Missing{});api.Accept[int](Pointer{})}
 `)},
	}
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		g, _, err := codegraph.Analyze(t.Context(), "interfaces", docs, codegraph.Options{Level: level, ModulePath: "example.org", Admission: codegraph.AnalysisAdmission()})
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]bool{"Poll": true, "TestPoll": true}
		for _, edge := range g.Relations() {
			if edge.Kind != codegraph.Calls || edge.Confidence != codegraph.Speculative {
				continue
			}
			from, _ := g.Node(edge.Source)
			to, _ := g.Node(edge.Target)
			if !want[from.Name] || to.QualifiedName != "Good.Run" || len(edge.Evidence) != 1 || edge.Evidence[0].Basis != "interface_argument" || edge.Evidence[0].Location == nil || edge.Evidence[0].Location.Path != "impl/setup.go" {
				t.Fatalf("%s %s -> %s %+v", level, from.Name, to.QualifiedName, edge)
			}
			checkDependencyEvidence(t, g, edge.ID)
			delete(want, from.Name)
		}
		if len(want) != 0 {
			t.Fatalf("%s missing injections %v", level, want)
		}
	}
}

// +case=Internal tests observe production injections for the same
// instantiated interface. Test-only arguments cannot reach production.
// +link=component://docs/frontend/go.md#语言能力与限制
func TestGoSDKInjectionViews(t *testing.T) {
	docs := []codegraph.Document{
		{Path: "p/prod.go", Content: []byte(`package p
 type Sink[T any] interface{ Send(T) }
 func Accept[T any](s Sink[T]){}
 type Item struct{}
 type Other struct{}
 type Impl struct{}
 func(Impl) Send(func(struct{Payload *Item})){}
 func Inject(Sink[func(struct{Payload *Item})]){}
 func Boot(){Inject(Impl{})}
 func Work(s Sink[func(struct{Payload *Item})]){s.Send(nil)}
 `)},
		{Path: "p/prod_test.go", Content: []byte(`package p
 import "example.org/other"
 type Alias = Item
 type Defined Item
 type Mock struct{}
 func(Mock) Send(func(struct{Payload *Item})){}
 func Setup(){Inject(Mock{})}
 func TestWork(s Sink[func(struct{Payload *Alias})]){s.Send(nil)}
 func TestOther(s Sink[func(struct{Payload *Other})]){s.Send(nil)}
 func TestExternal(s Sink[*Alias]){s.Send(nil)}
 func TestDistinct(s Sink[*other.Item]){s.Send(nil)}
 func TestDefined(s Sink[*Defined]){s.Send(nil)}
 func TestReader(s Sink[interface{Read(map[*Alias]chan [2][]Item) *Alias}]){s.Send(nil)}
 `)},
		{Path: "other/item.go", Content: []byte("package other; type Item struct{}")},
		{Path: "provider/boot.go", Content: []byte(`package provider
 import "example.org/p"
 type External struct{}
 func(External) Send(*p.Item){}
 type Nested struct{}
 func(Nested) Send(func(struct{Payload *p.Other})){}
 type Reader struct{}
 func(Reader) Send(interface{Read(map[*p.Item]chan [2][]p.Item) *p.Item}){}
 func Boot(){
  p.Accept[*p.Item](External{})
  p.Accept[func(struct{Payload *p.Other})](Nested{})
  p.Accept[interface{Read(map[*p.Item]chan [2][]p.Item) *p.Item}](Reader{})
 }
 `)},
	}
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		g, _, err := codegraph.Analyze(t.Context(), "views", docs, codegraph.Options{ModulePath: "example.org", Level: level, Admission: codegraph.AnalysisAdmission()})
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]codegraph.Confidence{
			"Work Sink.Send": codegraph.Constrained, "Work Impl.Send": codegraph.Speculative,
			"TestWork Sink.Send": codegraph.Constrained, "TestWork Impl.Send": codegraph.Speculative,
			"TestWork Mock.Send": codegraph.Speculative, "TestOther Sink.Send": codegraph.Constrained,
			"TestOther Nested.Send":  codegraph.Speculative,
			"TestExternal Sink.Send": codegraph.Constrained, "TestExternal External.Send": codegraph.Speculative,
			"TestDistinct Sink.Send": codegraph.Constrained, "TestDefined Sink.Send": codegraph.Constrained,
			"TestReader Sink.Send": codegraph.Constrained, "TestReader Reader.Send": codegraph.Speculative,
		}
		for _, edge := range g.Relations() {
			if edge.Kind != codegraph.Calls {
				continue
			}
			target, _ := g.Node(edge.Target)
			if target.Name != "Send" {
				continue
			}
			source, _ := g.Node(edge.Source)
			key := source.Name + " " + target.QualifiedName
			if edge.Confidence != want[key] {
				t.Fatalf("%s unexpected %s %s", level, key, edge.Confidence)
			}
			if edge.Confidence == codegraph.Speculative && (len(edge.Evidence) != 1 || edge.Evidence[0].Location == nil || edge.Evidence[0].Location.Path != target.Location.Path) {
				t.Fatal(edge)
			}
			delete(want, key)
		}
		if len(want) != 0 {
			t.Fatalf("%s missing %v", level, want)
		}
	}
}

// +case=A type parameter can itself be the receiver. Two slots instantiated
// with the same interface contribute separate implementations.
// +link=component://docs/compiler/analysis.md#接口实参分派
func TestGoInterfaceTypeParameterDispatch(t *testing.T) {
	docs := []codegraph.Document{
		{Path: "api/run.go", Content: []byte(`package api
type Sink interface { Send() }
func Apply[T Sink](first, second T) { second.Send() }`)},
		{Path: "impl/send.go", Content: []byte(`package impl
type A struct{}; func(A) Send(){}
type B struct{}; func(B) Send(){}`)},
		{Path: "app/setup.go", Content: []byte(`package app
import ("example.org/api"; "example.org/impl")
func Boot() { api.Apply[api.Sink](impl.A{}, impl.B{}) }`)},
	}
	for _, level := range []analysis.Level{analysis.O0, analysis.O1, analysis.O2} {
		opts := codegraph.Options{Level: level, ModulePath: "example.org", Admission: codegraph.AnalysisAdmission()}
		g, _, err := codegraph.Analyze(t.Context(), "type-param", docs, opts)
		if err != nil {
			t.Fatal(err)
		}
		b, _, err := buildTestBuilder(t.Context(), "type-param", docs[:2], opts)
		if err != nil {
			t.Fatal(err)
		}
		for _, edge := range b.Result().Relations() {
			if edge.Kind == codegraph.Calls && edge.Confidence == codegraph.Speculative {
				t.Fatalf("%s: missing injection produced %+v", level, edge)
			}
		}
		if _, err := addDocumentsSync(b, t.Context(), docs[2]); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(g.Relations(), b.Result().Relations()) {
			t.Fatalf("%s: supplemented relations differ from fresh build", level)
		}
		var implementations, contracts int
		for _, edge := range g.Relations() {
			if edge.Kind != codegraph.Calls || edge.Location.Path != "api/run.go" {
				continue
			}
			to, _ := g.Node(edge.Target)
			if to.QualifiedName == "Sink.Send" && edge.Confidence == codegraph.Constrained {
				contracts++
				continue
			}
			if to.QualifiedName != "B.Send" || edge.Confidence != codegraph.Speculative || len(edge.Evidence) != 1 || edge.Evidence[0].Basis != "interface_argument" || edge.Evidence[0].Location == nil || edge.Evidence[0].Location.Path != "app/setup.go" {
				t.Fatal(level, to.QualifiedName, edge)
			}
			checkDependencyEvidence(t, g, edge.ID)
			for _, q := range []string{
				"MATCH (:Document {path:'api/run.go'})-[d:depends_on]->(:Document {path:'impl/send.go'}) RETURN d",
				"MATCH (:Directory {path:'api'})-[d:depends_on]->(:Directory {path:'impl'}) RETURN d",
			} {
				rows := query(t, g, q, nil)
				if len(rows) != 1 || !slices.Contains(rows[0]["d"].(codegraph.Relation).SourceRelationIDs, edge.ID) {
					t.Fatal(level, q, rows)
				}
			}
			implementations++
		}
		want := 1
		if level == analysis.O0 {
			want = 0
		}
		if implementations != want || contracts != want {
			t.Fatalf("%s: %d implementations and %d contracts", level, implementations, contracts)
		}
	}
}
