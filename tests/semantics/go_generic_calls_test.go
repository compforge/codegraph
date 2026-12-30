package semantics_test

import (
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=Two open interface parameters can have identical types. Each
// selector keeps its own implementation and original injection site.
// +link=component://docs/frontend/go.md#语言能力与限制
func TestGoSDKGenericCalls(t *testing.T) {
	const api = `package api
type Sink[T any] interface{Send(T)}
func Inject[T any](s Sink[T], t T){ s.Send(t) }
func Other[T any](s Sink[T], t T){ s.Send(t) }
func Pair[T any](a,b Sink[T], t T){ send:=b.Send; send(t) }
func Replaced[T any](s Sink[T], t T){ s=nil; s.Send(t) }
func Escaped[T any](s Sink[T], t T){ _=&s; s.Send(t) }
func Uncalled[T any](s Sink[T], t T){s.Send(t)}
func Apply[F ~func()](cb F){cb()}
type Job[F ~func()] struct{Run F}
func Field[F ~func()](f F){job:=Job[F]{Run:f};job.Run()}
func Invalid[F ~func()|~int](f F){f()}
func MissingType(f Missing){f()}
func Unstable[F ~func()](f F){f=nil;f()}
func Control(s Sink[string]){s.Send("")}
func Restricted[T ~string](s Sink[T], t T){s.Send(t)}
func Mismatch[T any](s Sink[T], t T){s.Send(t)}`
	const impl = `package impl
import "example.org/api"
type Left struct{};func(Left)Send(int){}
type Right struct{};func(Right)Send(int){}
type Text struct{};func(*Text)Send(string){}
func Run(){}
func Setup(){
 api.Inject[int](Left{},0)
 api.Inject(&Text{},"")
 api.Pair(Left{},Right{},1)
 api.Other(Left{},2)
 api.Replaced(Left{},0)
 api.Escaped(Left{},0)
 api.Apply(Run)
 api.Field(Run)
 api.Invalid(Run)
 api.MissingType(Run)
 api.Unstable(Run)
 api.Restricted[int](Left{},0)
 api.Mismatch(&Text{},0)
 api.Apply(Bad)
 api.Apply[func(int)](Bad)
 api.Apply[func()](Bad)
}
func Bad(int){}`
	docs := []cg.Document{
		{Path: "api/calls.go", Content: []byte(api)},
		{Path: "impl/boot.go", Content: []byte(impl)},
		{Path: "impl/mock_test.go", Content: []byte(`package impl;import "example.org/api";type Mock struct{};func(Mock)Send(int){};func Fake(){};func TestSetup(){api.Inject(Mock{},0);api.Apply(Fake)}`)},
	}
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		b, _, err := buildTestBuilder(t.Context(), "generic", docs, cg.Options{Level: level, ModulePath: "example.org", Admission: cg.AnalysisAdmission()})
		if err != nil {
			t.Fatal(err)
		}
		for _, complete := range []bool{false, true} {
			if complete {
				if _, err := addDocumentsSync(b, t.Context(), cg.Document{Path: "api/missing.go", Content: []byte("package api;type Missing func()")}); err != nil {
					t.Fatal(err)
				}
			}
			g := b.Result()
			want := map[string]int{"Inject Left.Send": 8, "Inject Text.Send": 9, "Pair Right.Send": 10, "Other Left.Send": 11, "Apply Run": 14, "Field Run": 15, "MissingType Run": 17, "Control Text.Send": 9}
			contracts := map[string]bool{"Inject": true, "Other": true, "Pair": true, "Replaced": true, "Escaped": true, "Uncalled": true, "Control": true, "Restricted": true, "Mismatch": true}
			for _, edge := range g.Relations() {
				if edge.Kind != cg.Calls || edge.Location.Path != "api/calls.go" {
					continue
				}
				from, _ := g.Node(edge.Source)
				to, _ := g.Node(edge.Target)
				if to.QualifiedName == "Sink.Send" && edge.Confidence == cg.Constrained && contracts[from.Name] {
					delete(contracts, from.Name)
					continue
				}
				key := from.Name + " " + to.QualifiedName
				if want[key] == 0 || edge.Confidence != cg.Speculative || len(edge.Evidence) != 1 {
					t.Fatalf("%s complete=%v unexpected %s %+v", level, complete, key, edge)
				}
				basis := "interface_argument"
				if to.Name == "Run" {
					basis = "callable_argument"
				}
				proof := edge.Evidence[0]
				if proof.Basis != basis || proof.Location == nil || proof.Location.Path != "impl/boot.go" || proof.Location.Line != want[key] {
					t.Fatalf("%s %s proof %+v at %+v", level, key, proof, proof.Location)
				}
				checkDependencyEvidence(t, g, edge.ID)
				delete(want, key)
			}
			if len(contracts)+len(want) > 0 {
				t.Fatalf("%s complete=%v missing contracts=%v targets=%v", level, complete, contracts, want)
			}
		}
	}
}

// +case=Only the known operands of a partial parameter can disprove
// compatibility. A surviving candidate gives no method-level proof.
func TestGoSDKPartialGenericContracts(t *testing.T) {
	const src = `package p
type Pair[A,B any] struct{}
type Other[A,B any] struct{}
type Sink interface{Send(Pair[[]Missing,int],struct{Value Missing; Name string})}
type Good struct{};func(Good)Send(Pair[[]string,int],struct{Value int;Name string}){}
type Wrong struct{};func(Wrong)Send(Pair[[]string,string],struct{Value int;Name string}){}
type Foreign struct{};func(Foreign)Send(Other[[]string,int],struct{Value int;Name string}){}
type Fields struct{};func(Fields)Send(Pair[[]string,int],struct{Value int;Name int}){}`
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		g, _, err := cg.Analyze(t.Context(), "partial", []cg.Document{{Path: "p.go", Content: []byte(src)}}, cg.Options{Level: level})
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, edge := range g.Relations() {
			if edge.Kind != cg.Implements {
				continue
			}
			from, _ := g.Node(edge.Source)
			to, _ := g.Node(edge.Target)
			if from.Name != "Good" || to.Name != "Sink" || edge.Confidence != cg.Speculative {
				t.Fatal(level, from, to, edge)
			}
			count++
		}
		if count != 1 {
			t.Fatal(level, count)
		}
	}
}

// +case=The direct reference survives regardless of argument validity.
// A known callback still flows alongside missing sibling evidence.
// +link=component://docs/frontend/go.md#语言能力与限制
func TestGoSDKCallbackCallValidity(t *testing.T) {
	const partial = "func Use[T ~int8,V any](f func(),a,b T,v V){f()}"
	const valid = "api.Use(Run,1,int8(2),0)"
	for _, tc := range []struct {
		id, decl, first, second string
		want                    []string
	}{
		{"complete", partial, valid, "api.Use(Other,1,int8(2),0)", []string{"Run", "Other"}},
		{"partial", partial, valid, "api.Use(Other,1,int8(2),unknown)", []string{"Run", "Other"}},
		{"unknown-callback", partial, valid, "api.Use(unknown,1,int8(2),0)", nil},
		{"overflow", "func Use(f func(),n uint8){f()}", "api.Use(Run,0)", "api.Use(Other,1024)", []string{"Run"}},
		{"extra-types", "func Use[F ~func()](f F){f()}", "api.Use(Run)", "api.Use[int,int](Other)", []string{"Run"}},
		{"conflict", "func Use[F ~func(),T any](f F,a,b T){f()}", "api.Use(Run,0,0)", "api.Use(Other,1,false)", []string{"Run"}},
	} {
		docs := []cg.Document{
			{Path: "api/use.go", Content: []byte("package api;" + tc.decl)},
			{Path: "app/boot.go", Content: []byte(`package app;import "example.org/api";func Run(){};func Other(){};func Boot(){
` + tc.first + "\n" + tc.second + "}")},
		}
		for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
			t.Run(tc.id+"/"+string(level), func(t *testing.T) {
				g, _, err := cg.Analyze(t.Context(), "validity", docs, cg.Options{Level: level, ModulePath: "example.org", Admission: cg.AnalysisAdmission()})
				if err != nil {
					t.Fatal(err)
				}
				want := map[string]int{}
				for i, name := range tc.want {
					want[name] = i + 2
				}
				direct := map[int]bool{2: true, 3: true}
				for _, edge := range g.Relations() {
					if edge.Kind != cg.Calls {
						continue
					}
					from, _ := g.Node(edge.Source)
					to, _ := g.Node(edge.Target)
					if from.Name == "Boot" && to.Name == "Use" {
						delete(direct, edge.Location.Line)
					}
					if from.Name != "Use" {
						continue
					}
					if want[to.Name] == 0 || edge.Confidence != cg.Speculative || len(edge.Evidence) != 1 {
						t.Fatalf("unexpected callback %s %+v", to.Name, edge)
					}
					proof := edge.Evidence[0]
					if proof.Basis != "callable_argument" || proof.Location == nil || proof.Location.Path != "app/boot.go" || proof.Location.Line != want[to.Name] {
						t.Fatalf("%s proof %+v at %+v", to.Name, proof, proof.Location)
					}
					checkDependencyEvidence(t, g, edge.ID)
					delete(want, to.Name)
				}
				if len(want)+len(direct) > 0 {
					t.Fatalf("missing callbacks %v or references %v", want, direct)
				}
			})
		}
	}
}

// +case=An omitted generic formal leaves independent inputs visible.
// Supplying the type declaration removes only incompatible invocations.
// +link=component://docs/frontend/go.md#语言能力与限制
func TestGoSDKPartialFormal(t *testing.T) {
	checkGoPartialCalls(t, "[T any](f func(),s Sink,x Missing[T])", "type Missing[T any] []T",
		"api.Use(Run,A{},[]int{1})",
		"api.Use(Other,B{},false)")
}

// +case=Missing constraint declarations leave compatible operands open.
// Independently conflicting arguments never supply callback or receiver
// evidence, even if a nested argument has an unresolved input.
// +link=component://docs/frontend/go.md#语言能力与限制
func TestGoSDKPartialConstraint(t *testing.T) {
	checkGoPartialCalls(t, "[T ~[]Missing](f func(),s Sink,a,b T)", "type Missing = int",
		"api.Use(Run,A{},[]int{},[]int{})",
		"api.Use(Other,B{},[]string{},[]string{})",
		"api.Use(Bad,C{},[]int{},[]string{})",
		"api.Use(Bad,C{},[]string{},values(missing))")
}

func checkGoPartialCalls(t *testing.T, signature, supplement string, calls ...string) {
	t.Helper()
	const prelude = `package app
import "example.org/api"
type A struct{};func(A)Send(){}
type B struct{};func(B)Send(){}
type C struct{};func(C)Send(){}
func Run(){};func Other(){};func Bad(){}
func values(int)[]int{return nil}
func Boot(){
`
	firstLine := strings.Count(prelude, "\n") + 1
	setup := prelude + strings.Join(calls, "\n") + "}"
	docs := []cg.Document{
		{Path: "api/use.go", Content: []byte(`package api
type Sink interface{Send()}
func Use` + signature + `{f();s.Send()}`)},
		{Path: "app/boot.go", Content: []byte(setup)},
	}
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		b, _, err := buildTestBuilder(t.Context(), "partial", docs, cg.Options{Level: level, ModulePath: "example.org", Admission: cg.AnalysisAdmission()})
		if err != nil {
			t.Fatal(err)
		}
		for _, complete := range []bool{false, true} {
			want := map[string]int{"Run": firstLine, "A.Send": firstLine}
			if complete {
				if _, err := addDocumentsSync(b, t.Context(), cg.Document{Path: "api/type.go", Content: []byte("package api;" + supplement)}); err != nil {
					t.Fatal(err)
				}
			} else {
				want["Other"], want["B.Send"] = firstLine+1, firstLine+1
			}
			direct := map[int]bool{}
			for i := range calls {
				direct[firstLine+i] = true
			}
			contract := false
			g := b.Result()
			for _, edge := range g.Relations() {
				if edge.Kind != cg.Calls {
					continue
				}
				to, _ := g.Node(edge.Target)
				if edge.Location.Path == "app/boot.go" {
					if to.Name == "Use" {
						delete(direct, edge.Location.Line)
						checkDependencyEvidence(t, g, edge.ID)
					}
					continue
				}
				if to.QualifiedName == "Sink.Send" && edge.Confidence == cg.Constrained && !contract {
					contract = true
					continue
				}
				line := want[to.QualifiedName]
				if line == 0 || edge.Confidence != cg.Speculative || len(edge.Evidence) != 1 {
					t.Fatalf("%s complete=%v unexpected %s %+v", level, complete, to.QualifiedName, edge)
				}
				proof := edge.Evidence[0]
				basis := "callable_argument"
				if to.Name == "Send" {
					basis = "interface_argument"
				}
				if proof.Basis != basis || proof.Location == nil || proof.Location.Path != "app/boot.go" || proof.Location.Line != line {
					t.Fatalf("%s complete=%v %s proof %+v at %+v", level, complete, to.QualifiedName, proof, proof.Location)
				}
				checkDependencyEvidence(t, g, edge.ID)
				delete(want, to.QualifiedName)
			}
			if !contract || len(want)+len(direct) != 0 {
				t.Fatalf("%s complete=%v contract=%v missing %v direct %v", level, complete, contract, want, direct)
			}
		}
	}
}
