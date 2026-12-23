package main

import (
	"fmt"

	cg "github.com/compforge/codegraph"
)

// The final boolean in each ID tracks the declaration of Missing.
// Factory remains absent in every fixture with a written callable type.
func ordinary() []fixture {
	const factory = `package fac;import . "example.org/model";%s` +
		"type F func() %[2]s;func Open() %[2]s {panic(0)};var Load func() %[2]s;" +
		"var Typed F;type G = func() %[2]s;var Alias G;func Tuple()(int,%[2]s){panic(0)}"
	const caller = `package app;import "example.org/fac";func Use(param fac.F){%s;%s; v:=x%s;v.Save();_=v.Name}`
	model := document("model/model.go", "package model;type A struct{Name string};func(*A) Save(){};type B struct{Name string};func(*B) Save(){}")
	expected := []string{"calls model/model.go A.Save", "reads model/model.go A.Name"}
	var fixtures []fixture
	for _, source := range []string{"fac.Open", "fac.Load", "param", "fac.Typed", "fac.Alias", "fac.Tuple"} {
		assign := "x:=load()"
		if source == "fac.Tuple" {
			assign = "_,x:=load()"
		}
		for _, sig := range []struct{ result, read string }{
			{"*A", ""}, {"[]*A", "[0]"}, {"map[any]*A", "[1]"},
			{"struct{Other Missing; Value *A}", ".Value"},
			{"map[int]struct{Other Missing; Value *A}", "[1].Value"},
			{"struct{Other any; Value *A}", ".Value"},
		} {
			for _, prefix := range []string{"var load Factory=", "load:=", "var copy Factory="} {
				load := prefix + source
				if prefix == "var copy Factory=" {
					load += ";load:=copy"
				}
				call := document("app/use.go", fmt.Sprintf(caller, load, assign, sig.read))
				for _, extra := range []string{"", "type Missing int;"} {
					id := fmt.Sprintf("%s/%s/%s/%t", source, sig.result, prefix, extra != "")
					fac := document("fac/fac.go", fmt.Sprintf(factory, extra, sig.result))
					fixtures = append(fixtures, fixture{"ordinary", id, []cg.Document{call, fac, model}, expected, checkResults})
				}
			}
		}
	}
	return fixtures
}
