package main

import (
	"fmt"
	"strings"

	cg "github.com/compforge/codegraph"
)

func nested() []fixture {
	var fixtures []fixture
	for _, view := range []string{"imported", "local", "test"} {
		kinds := []string{"plain", "alias"}
		if view == "imported" {
			kinds = append(kinds, "dotbox", "dotalias")
		}
		for _, kind := range kinds {
			for _, wrap := range []struct{ result, read string }{
				{"%s", ""}, {"[]%s", "[0]"}, {"map[int]%s", "[0]"}, {"struct{Data %s}", ".Data"},
			} {
				for _, load := range []string{"load:=fac.Open[model.A]", "var load Factory=fac.Open[model.A]", "var load Factory=c.Field", "var load Factory=c.Load"} {
					for _, extra := range []string{"", "type Missing int;"} {
						fixtures = append(fixtures, nestedCase(view, kind, wrap.result, wrap.read, load, extra))
					}
				}
			}
		}
	}
	return fixtures
}

func nestedCase(view, kind, wrap, read, load, extra string) fixture {
	const body = ";res:=load()%s; x:=res.Right[1].Value;x.Save();_=x.Name;y:=res.Left;y.Call();_=y.Code}"
	const factory = `package fac;import . "example.org/ext";%s` +
		"func Open[Y any]()%[2]s{panic(0)};type Client[Y any] %s"
	client := "struct{Field func()%s}"
	if load == "var load Factory=c.Load" {
		client = "interface{Load()%s}"
	}
	path := "app/app.go"
	caller := `package app;import("example.org/fac";"example.org/model");func Use(c fac.Client[model.A]){`
	if view == "test" {
		path = "fac/use_test.go"
		caller = `package fac;import("example.org/model");func Use(c Client[model.A]){`
		load = strings.ReplaceAll(load, "fac.", "")
	}

	box := "type Box[P,Q any] struct{ Left P; Right Q };type Row[Y any]=Box[*Remote,map[int]Pair[Missing,*Y]];"
	imported := ""
	if strings.HasPrefix(kind, "dot") {
		imported, box = box, ""
	}
	pair := extra + "type Pair[K,V any]struct{Value V};"
	if view == "imported" {
		imported += pair
	} else {
		box = pair + box
	}
	result := "Box[*Remote,map[int]Pair[Missing,*Y]]"
	if strings.HasSuffix(kind, "alias") {
		result = "Row[Y]"
	}
	result = fmt.Sprintf(wrap, result)
	docs := []cg.Document{
		document(path, caller+load+fmt.Sprintf(body, read)),
		document("fac/fac.go", fmt.Sprintf(factory, box, result, fmt.Sprintf(client, result))),
		document("ext/ext.go", "package ext;"+imported+"type Remote struct{Code int};func(*Remote)Call(){}"),
		document("model/model.go", "package model;type A struct{Name string};func(*A) Save(){};type B struct{Name string;Code int};func(*B) Save(){};func(*B)Call(){}"),
	}
	id := fmt.Sprintf("%s/%s/%s/%s/%t", view, kind, wrap, load, extra != "")
	expected := []string{"calls model/model.go A.Save", "reads model/model.go A.Name", "calls ext/ext.go Remote.Call", "reads ext/ext.go Remote.Code"}
	return fixture{"nested", id, docs, expected, checkResults}
}
