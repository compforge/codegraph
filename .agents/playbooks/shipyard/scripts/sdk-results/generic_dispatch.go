package main

import (
	cg "github.com/compforge/codegraph"
)

// The caller also supplies a namesake to a different function. Only the
// intended slot may feed an open receiver, even with identical method sets.
func genericDispatch() []fixture {
	var out []fixture
	for _, tc := range []struct {
		id, params, body, args string
		want                   bool
	}{
		{"direct", "s Sink[T]", "s.Send(t)", "Worker{}", true},
		{"pointer", "s Sink[T]", "s.Send(t)", "&Worker{}", true},
		{"method-copy", "s Sink[T]", "m:=s.Send;m(t)", "Worker{}", true},
		{"receiver-copy", "s Sink[T]", "r:=s;r.Send(t)", "Worker{}", true},
		{"slot", "a,s Sink[T]", "s.Send(t)", "Other{},Worker{}", true},
		{"alias", "s Alias[T]", "s.Send(t)", "Worker{}", true},
		{"reassigned", "s Sink[T]", "s=nil;s.Send(t)", "Worker{}", false},
		{"escaped", "s Sink[T]", "_=&s;s.Send(t)", "Worker{}", false},
		{"shadow", "s Sink[T]", "{var s Sink[T];s.Send(t)}", "Worker{}", false},
		{"wrong-instance", "s Sink[T]", "s.Send(t)", "Text{}", false},
		{"nil", "s Sink[T]", "s.Send(t)", "nil", false},
	} {
		for _, inst := range []string{"", "[int]"} {
			expected := []string{"constrained receiver_type Use Sink.Send", "constrained receiver_type Uncalled Sink.Send"}
			if tc.want {
				expected = append(expected, "speculative interface_argument Use Worker.Send")
			}
			docs := []cg.Document{
				document("api/use.go", "package api;type Sink[T any] interface{Send(T)};type Alias[T any]=Sink[T];func Neighbor[T any](s Sink[T], t T){};func Uncalled[T any](s Sink[T], t T){s.Send(t)};func Use[T any]("+tc.params+",t T){"+tc.body+"}"),
				document("app/setup.go", `package app;import "example.org/api";type Worker struct{};func(Worker)Send(int){};type Other struct{};func(Other)Send(int){};type Text struct{};func(Text)Send(string){};func Boot(){api.Neighbor(Other{},0);api.Neighbor(Text{},"");api.Use`+inst+"("+tc.args+",0)}"),
			}
			out = append(out, fixture{"generic-dispatch", tc.id + inst, docs, expected, checkInjection})
		}
	}
	return out
}
