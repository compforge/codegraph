package semantics_test

import (
	"testing"

	"github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=Only the callee binding can distinguish a Go conversion from a nested call or a shadowing callback.
// +link=component://docs/frontend/go.md#语言能力与限制
func TestGoConversionTargets(t *testing.T) {
	g, r, err := codegraph.Analyze(t.Context(), "conversions", []codegraph.Document{
		{Path: "go.mod", Content: []byte("module example.org/app\n")},
		{Path: "model/id.go", Content: []byte("package model\ntype ID string")},
		{Path: "types.go", Content: []byte("package app\ntype Alias = string\ntype List[T any] []T")},
		{Path: "main.go", Content: []byte(`package app
import m "example.org/app/model"
type Local string
func Input() string { return "" }
func Entry() {
    _ = Local(Input())
    _ = m.ID(Alias("a"))
    _ = List[int](nil)
    Missing(Local("b"))
}
func Shadow(Local func(string)) { Local("c") }
`)},
	}, codegraph.Options{})
	if err != nil {
		t.Fatal(err)
	}
	gaps := map[string]string{}
	var count int
	for _, d := range r.Gaps() {
		if d.Relation == codegraph.Calls {
			count++
			gaps[d.Message] = d.Code
		}
	}
	if count != 2 || gaps["Missing"] != "unresolved_call" || gaps["Local"] != "dynamic_call" {
		t.Errorf("call diagnostics: %v", gaps)
	}
	sites := query(t, g, `MATCH (s:CallSite) RETURN s`, nil)
	if len(sites) != 3 {
		t.Errorf("got %d call sites, want 3: %v", len(sites), sites)
	}
	if len(query(t, g, `MATCH (:Function {name:'Entry'})-[:calls]->(:Function {name:'Input'}) RETURN 1`, nil)) != 1 {
		t.Error("missing inner call")
	}
	for _, q := range []string{
		`MATCH (:Function {name:'Entry'})-[:uses_type]->(t) RETURN t`,
		`MATCH (:TypeUse)-[:binds_to]->(t) RETURN t`,
	} {
		types := map[string]int{}
		for _, row := range query(t, g, q, nil) {
			types[row["t"].(codegraph.Node).Name]++
		}
		if len(types) != 4 || types["ID"] != 1 || types["Alias"] != 1 || types["Local"] != 2 || types["List"] != 1 {
			t.Errorf("%s: %v", q, types)
		}
	}
}

// +case=An invalid conversion of a known operand supplies no selector evidence.
// +link=component://docs/frontend/go.md#标准库签名
func TestGoRejectedConversionReceiver(t *testing.T) {
	docs := []codegraph.Document{
		{Path: "id/id.go", Content: []byte("package id; type Label string; func (Label) Good() {}")},
		{Path: "main.go", Content: []byte(`package p
import "example.org/id"
func Invalid(){ id.Label(true).Good() }`)},
	}
	g, _, err := codegraph.Analyze(t.Context(), "invalid-conversion", docs, codegraph.Options{ModulePath: "example.org"})
	if err != nil {
		t.Fatal(err)
	}
	if len(query(t, g, "MATCH (:Function {name:'Invalid'})-[:calls]->(:Method {name:'Good'}) RETURN 1", nil)) != 0 {
		t.Fatal("invalid conversion supplied a method receiver")
	}
}

// +case=Adding a declaration reclassifies an unresolved call without changing the published partial graph.
func TestGoConversionRebind(t *testing.T) {
	ctx := t.Context()
	b, r, err := buildTestBuilder(ctx, "partial", []codegraph.Document{{Path: "main.go", Content: []byte("package p\nfunc F() { _ = ID(1) }")}}, codegraph.Options{})
	if err != nil {
		t.Fatal(err)
	}
	before := b.Result()
	if !hasDiagnostic(r, "unresolved_call") {
		t.Fatal(r.Gaps())
	}
	r, err = addDocumentsSync(b, ctx, codegraph.Document{Path: "id.go", Content: []byte("package p\ntype ID int")})
	if err != nil {
		t.Fatal(err)
	}
	const sites = `MATCH (c:CallSite {name:'ID'}) RETURN c`
	if hasDiagnostic(r, "unresolved_call") || len(query(t, b.Result(), sites, nil)) != 0 || len(query(t, before, sites, nil)) != 1 {
		t.Fatalf("unexpected call after rebinding: %v", r.Gaps())
	}
}

// +case=A spelling alone cannot decide whether a name denotes a builtin,
// a package function, an indexed value, or a conversion.
func TestGoSDKApplicationKinds(t *testing.T) {
	docs := []codegraph.Document{
		{Path: "lib/types.go", Content: []byte("package lib; type ID int;func Input()int{return 1};type Result struct{};func(Result) Run(){}")},
		{Path: "app/names.go", Content: []byte(`package app
 import "example.org/lib"
 func len(x int) int{return x}
 func new(x int) lib.Result{return lib.Result{}}
 func append(int) {}
 var handlers []func(int)
 const index=0
 type Alias=lib.ID
 func F[T any](x T){}
 `)},
		{Path: "app/use.go", Content: []byte(`package app
 import . "example.org/lib"
 func Use(){append(len(1));new(0).Run();handlers[index](2);_=Alias(Input());_=(*ID)(nil);F[ID](0)}
 func Shadow(len func(int)){len(3)}
 func Invalid(f int){f(0)}
 func Try(){Invalid(append)}
 `)},
	}
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		g, _, err := codegraph.Analyze(t.Context(), "kinds", docs, codegraph.Options{Level: level, ModulePath: "example.org", Admission: codegraph.AnalysisAdmission()})
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]bool{"calls append": true, "calls len": true, "calls new": true, "calls Result.Run": true, "calls Input": true, "calls F": true, "reads handlers": true, "reads index": true, "uses_type Alias": true}
		for _, e := range g.Relations() {
			if e.Location.Path != "app/use.go" || !e.Kind.IsDependency() {
				continue
			}
			from, _ := g.Node(e.Source)
			to, _ := g.Node(e.Target)
			if (from.Name == "Shadow" || from.Name == "Invalid") && e.Kind == codegraph.Calls {
				t.Fatal("shadowed package function", e)
			}
			if from.Name != "Use" {
				continue
			}
			key := string(e.Kind) + " " + to.QualifiedName
			if key == "uses_type ID" {
				continue
			}
			if !want[key] {
				t.Fatalf("%s unexpected %s %+v", level, key, e)
			}
			delete(want, key)
			if to.Location.Path == "lib/types.go" {
				checkDependencyEvidence(t, g, e.ID)
			}
		}
		if len(want) != 0 {
			t.Fatalf("%s missing %v", level, want)
		}
	}
}
