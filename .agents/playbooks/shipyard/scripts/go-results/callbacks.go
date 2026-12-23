package main

import (
	cg "github.com/compforge/codegraph"
)

func callbacks() []fixture {
	var out []fixture
	for _, tc := range []struct {
		id, decl, use, want string
	}{
		{"plain", "func Use(f func()){f()}", "api.Use(Run)", "Run"},
		{"void", "func Use[F ~func()](f F){f()}", "api.Use(Run)", "Run"},
		{"value", "func Use[F ~func()int](f F){_=f()}", "api.Use(Load)", "Load"},
		{"tuple", "func Use[F ~func()(int,int)](f F){_,_=f()}", "api.Use(Pair)", "Pair"},
		{"named", "type Fn interface{~func()};func Use[F Fn](f F){f()}", "api.Use(Run)", "Run"},
		{"alias", "type Fn = func();func Use[F ~Fn](f F){f()}", "api.Use(Run)", "Run"},
		{"union", "type Fn func();func Use[F func()|Fn](f F){f()}", "api.Use(Run)", "Run"},
		{"field", "type Job[F ~func()]struct{Call F};func Use[F ~func()](f F){j:=Job[F]{Call:f};j.Call()}", "api.Use(Run)", "Run"},
		{"copy", "func Use[F ~func()](f F){g:=f;defer g()}", "api.Use(Run)", "Run"},
		{"missing-result", "func Use[F ~func()Missing](f F){_=f()}", "api.Use(Load)", "Load"},
		{"unknown-operand", "func Use(f Missing){f()}", "api.Use(Run)", "Run"},
		{"unknown-caller", "func Use[F ~func()](f F){f()}", "api.Use(Run);api.Use(unknown)", ""},
		{"generic-extra", "func Use[F ~func()](f F){f()}", "api.Use(Run);api.Use(Run,Run)", "Run"},
		{"generic-empty", "func Use[F ~func()](f F){f()}", "api.Use(Run);api.Use()", "Run"},
		{"plain-extra", "func Use(f func()){f()}", "api.Use(Run);api.Use(Run,Run)", "Run"},
		{"plain-type", "func Use(f func()){f()}", "api.Use(Run);api.Use(1)", "Run"},
		{"plain-sibling", "func Use(f func(),n int){f()}", `api.Use(Run,0);api.Use(Unexpected,"bad")`, "Run"},
		{"tuple-input", "func Use(f func(),n int){f()}", "api.Use(Run,0);api.Use(Couple())", ""},
		{"unknown-tuple", "func Use(f func(),n int){f()}", "api.Use(Run,0);api.Use(Unknown())", ""},
		{"plain-unknown", "func Use(f func()){f()}", "api.Use(Run);api.Use(unknown)", ""},
		{"wrong-signature", "func Use[F ~func()](f F){f()}", "api.Use(Run);api.Use(Bad)", "Run"},
		{"wrong-constraint", "func Use[F ~func()](f F){f()}", "api.Use(Run);api.Use[func(int)](Bad)", "Run"},
		{"wrong-argument", "func Use[F ~func()](f F){f()}", "api.Use(Run);api.Use[func()](Bad)", "Run"},
		{"any", "func Use[F any](f F){f()}", "api.Use(Run)", ""},
		{"integer", "func Use[F ~int](f F){f()}", "api.Use(Run)", ""},
		{"mixed", "func Use[F ~func()|~int](f F){f()}", "api.Use(Run)", ""},
		{"different-signatures", "func Use[F ~func()|~func(int)](f F){f()}", "api.Use(Run)", ""},
		{"reassigned", "func Use[F ~func()](f F){f=nil;f()}", "api.Use(Run)", ""},
		{"conversion", "type Fn func();func Use[F ~func()](f F){_=Fn(f)}", "api.Use(Run)", ""},
		{"indexed", "func Use[F ~func()](f F){fs:=[]F{f};fs[0]()}", "api.Use(Run)", ""},
	} {
		var expected []string
		if tc.want != "" {
			expected = []string{"speculative callable_argument Use " + tc.want}
		}
		docs := []cg.Document{
			document("api/use.go", "package api;"+tc.decl),
			document("app/setup.go", `package app;import "example.org/api";func Run(){};func Unexpected(){};func Couple()(func(),int){return Unexpected,0};func Bad(int){};func Load()int{return 0};func Pair()(int,int){return 0,0};func Boot(){`+tc.use+"}"),
		}
		out = append(out, fixture{"callbacks", tc.id, docs, expected, checkInjection})
	}
	return out
}
