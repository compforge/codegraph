package main

import (
	"fmt"

	cg "github.com/compforge/codegraph"
)

// Each order must preserve independent result slots and suppress
// contradictory targets even after the missing types are admitted.
func merged() []fixture {
	const factory = `package fac;type Pair[K,V any] struct{Value V};type Row[T any]=Pair[Missing,*T];
type Left[T any] interface{Load()Row[T]};type Right[T any] interface{Load()%s};
type Child[T any] interface{Left[T]};type Both[A,B any] interface{%s}`
	const caller = `package app;import("example.org/fac";"example.org/model");func Use(c fac.Both[model.A,model.B]){%s;x.Save();_=x.Name}`
	model := document("model/model.go", "package model;type A struct{Name string};func(*A)Save(){};type B struct{Name string};func(*B)Save(){}")
	var fixtures []fixture
	for _, tc := range []struct {
		right, result string
		conflict      bool
	}{
		{"Right[A]", "Row[T]", false},
		{"Right[A]", "Alias[T]", false},
		{"Right[B]", "Row[T]", true},
		{"Child[B]", "Row[T]", true},
	} {
		var expected []string
		if !tc.conflict {
			expected = []string{"calls model/model.go A.Save", "reads model/model.go A.Name"}
		}
		for _, embed := range []string{"Left[A];" + tc.right, tc.right + ";Left[A]"} {
			for _, call := range []string{"x:=c.Load().Value", "f:=c.Load;x:=f().Value", "var f Factory=c.Load;g:=f;x:=g().Value"} {
				app := document("app/use.go", fmt.Sprintf(caller, call))
				for _, extra := range []string{"", ";type Missing int;type Alias[T any]=Row[T]"} {
					fac := document("fac/fac.go", fmt.Sprintf(factory, tc.result, embed)+extra)
					id := fmt.Sprintf("%s/%s/%s/%t", embed, tc.result, call, extra != "")
					fixtures = append(fixtures, fixture{"merged", id, []cg.Document{app, fac, model}, expected, checkResults})
				}
			}
		}
	}
	return fixtures
}
