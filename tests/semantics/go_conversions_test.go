package semantics_test

import (
	"testing"

	"github.com/compforge/codegraph"
)

// +case=Only the callee binding can distinguish a Go conversion from a nested call or a shadowing callback.
// +link=component://docs/languages.md#go
func TestGoConversionTargets(t *testing.T) {
	g, r, err := codegraph.Build(t.Context(), "conversions", []codegraph.Document{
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
	for _, d := range r.Diagnostics {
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

// +case=Adding a declaration reclassifies an unresolved call without changing the published partial graph.
func TestGoConversionRebind(t *testing.T) {
	ctx := t.Context()
	b, r, err := buildTestBuilder(ctx, "partial", []codegraph.Document{{Path: "main.go", Content: []byte("package p\nfunc F() { _ = ID(1) }")}}, codegraph.Options{})
	if err != nil {
		t.Fatal(err)
	}
	before := b.Result()
	if !hasDiagnostic(r, "unresolved_call") {
		t.Fatal(r.Diagnostics)
	}
	r, err = addDocumentsSync(b, ctx, codegraph.Document{Path: "id.go", Content: []byte("package p\ntype ID int")})
	if err != nil {
		t.Fatal(err)
	}
	const sites = `MATCH (c:CallSite {name:'ID'}) RETURN c`
	if hasDiagnostic(r, "unresolved_call") || len(query(t, b.Result(), sites, nil)) != 0 || len(query(t, before, sites, nil)) != 1 {
		t.Fatalf("unexpected call after rebinding: %v", r.Diagnostics)
	}
}
