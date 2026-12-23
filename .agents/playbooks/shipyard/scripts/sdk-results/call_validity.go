package main

import cg "github.com/compforge/codegraph"

// Both joins observe the same pair of invocations. A rejected call
// supplies neither operand. An unknown callback blocks only its own join.
func callValidity() []fixture {
	const generic = "[T ~int8,V any](f func(),s Sink,a,b T,v V)"
	const first = "api.Use(Run,A{},1,int8(2),0)"
	const plain = "(f func(),s Sink,n uint8)"
	const zero = "api.Use(Run,A{},0)"
	const partial = "[T any](f func(),s Sink,x Missing[T])"
	const inferred = "api.Use(Run,A{},[]int{1})"
	const constraint = "[T ~[]Missing](f func(),s Sink,a,b T)"
	const slices = "api.Use(Run,A{},[]int{},[]int{})"
	var out []fixture
	for _, tc := range []struct {
		id, signature, valid, other string
		callbacks, receivers        []string
	}{
		{"complete", generic, first, "api.Use(Other,B{},1,int8(2),0)", []string{"Run", "Other"}, []string{"A", "B"}},
		{"partial", generic, first, "api.Use(Other,B{},1,int8(2),missing)", []string{"Run", "Other"}, []string{"A", "B"}},
		{"unknown-callback", generic, first, "api.Use(missing,B{},1,int8(2),0)", nil, []string{"A", "B"}},
		{"named-function", "[T Handler,V any](f T,s Sink,g T,v V)", "api.Use(Run,A{},api.Handler(Run),0)", "api.Use(Other,B{},api.Handler(Run),missing)", []string{"Run", "Other"}, []string{"A", "B"}},
		{"typed-constraint", generic, first, "api.Use(Other,B{},int(1),int(2),missing)", []string{"Run"}, []string{"A"}},
		{"overflow", plain, zero, "api.Use(Other,B{},1024)", []string{"Run"}, []string{"A"}},
		{"constant-expression", plain, zero, "api.Use(Other,B{},200+100)", []string{"Run"}, []string{"A"}},
		{"nested", plain, zero, "api.Use(Other,B{},get(missing))", []string{"Run", "Other"}, []string{"A", "B"}},
		{"nested-type", plain, zero, "api.Use(Other,B{},flag(missing))", []string{"Run"}, []string{"A"}},
		{"result-context", plain, zero, "_=api.Use(Other,B{},0)", []string{"Run", "Other"}, []string{"A", "B"}},
		{"excess-types", "[F ~func()](f F,s Sink)", "api.Use(Run,A{})", "api.Use[int,int](Other,B{})", []string{"Run"}, []string{"A"}},
		{"conflict", "[F ~func(),T any](f F,s Sink,a,b T)", "api.Use(Run,A{},0,0)", "api.Use(Other,B{},1,false)", []string{"Run"}, []string{"A"}},
		{"missing-type", "[T any](f func(),s Sink,x T)", zero, "api.Use[Missing](Other,B{},2)", []string{"Run", "Other"}, []string{"A", "B"}},
		{"explicit-constraint", "[T ~int8](f func(),s Sink,n int)", "api.Use[int8](Run,A{},0)", "api.Use[int](Other,B{},missing)", []string{"Run"}, []string{"A"}},
		{"partial-overflow", "(f func(),s Sink,n uint8,x int)", "api.Use(Run,A{},0,0)", "api.Use(Other,B{},1024,missing)", []string{"Run"}, []string{"A"}},
		{"missing-formal", partial, inferred, "api.Use[int](Other,B{},[]int{2})", []string{"Run", "Other"}, []string{"A", "B"}},
		{"missing-formal-arity", partial, inferred, "api.Use(Other,B{},[]int{},0)", []string{"Run"}, []string{"A"}},
		{"missing-formal-unknown-callback", partial, inferred, "api.Use(missing,B{},[]int{})", nil, []string{"A", "B"}},
		{"missing-formal-type", "[T any](f func(),s Sink,x Missing[T],n int)", "api.Use(Run,A{},1,0)", "api.Use(Other,B{},1,false)", []string{"Run"}, []string{"A"}},
		{"missing-formal-constraint", "[T ~int](f func(),s Sink,x Missing[T])", inferred, "api.Use[bool](Other,B{},1)", []string{"Run"}, []string{"A"}},
		{"missing-formal-conflict", "[T,U any](f func(),s Sink,x Missing[T],a,b []U)", "api.Use(Run,A{},1,[]int{},[]int{})", "api.Use(Other,B{},1,[]int{},[]string{})", []string{"Run"}, []string{"A"}},
		{"missing-formal-nested", "[T any](f func(),s Sink,x []Missing[T])", "api.Use(Run,A{},[][]int{})", "api.Use(Other,B{},[][]int{})", []string{"Run", "Other"}, []string{"A", "B"}},
		{"dependent-formal-conflict", "[T any,S ~[]T](f func(),s Sink,a,b S)", "api.Use(Run,A{},[]int{},[]int{})", "api.Use(Other,B{},[]int{},[]string{})", []string{"Run"}, []string{"A"}},
		{"open-formal-conflict", "[T any](f func(),s Sink,a,b []T)", "api.Use(Run,A{},[]int{},[]int{})", "api.Use(Other,B{},[]int{},[]string{})", []string{"Run"}, []string{"A"}},
		{"missing-constraint", constraint, slices, "api.Use(Other,B{},[]string{},[]string{})", []string{"Run", "Other"}, []string{"A", "B"}},
		{"missing-constraint-conflict", constraint, slices, "api.Use(Other,B{},[]int{},[]string{})", []string{"Run"}, []string{"A"}},
		{"missing-constraint-unknown-callback", constraint, slices, "api.Use(missing,B{},[]int{},[]int{})", nil, []string{"A", "B"}},
		{"missing-constraint-nested", constraint, slices, "api.Use(Other,B{},[]int{},values(missing))", []string{"Run", "Other"}, []string{"A", "B"}},
		{"missing-constraint-nested-conflict", constraint, slices, "api.Use(Other,B{},[]string{},values(missing))", []string{"Run"}, []string{"A"}},
		{"missing-constraint-explicit", constraint, slices, "api.Use[[]int](Other,B{},[]int{},[]int{})", []string{"Run", "Other"}, []string{"A", "B"}},
		{"missing-constraint-instance", constraint, slices, "api.Use[[]int](Other,B{},[]int{},values(missing))", []string{"Run", "Other"}, []string{"A", "B"}},
		{"missing-constraint-sibling", "[T ~int,U ~[]Missing](f func(),s Sink,x int)", "api.Use[int,[]int](Run,A{},0)", "api.Use[bool,[]int](Other,B{},missing)", []string{"Run"}, []string{"A"}},
		{"missing-constraint-container", "[T ~[]Missing](f func(),s Sink,a,b []T)", "api.Use(Run,A{},[][]int{},[][]int{})", "api.Use(Other,B{},[][]int{},[][]string{})", []string{"Run"}, []string{"A"}},
		{"nested-body", "(f func(),s Sink,x func())", "api.Use(Run,A{},Run)", "api.Use(Other,B{},func(){missing()})", []string{"Run", "Other"}, []string{"A", "B"}},
	} {
		want := []string{"constrained receiver_type Use Sink.Send"}
		for _, cb := range tc.callbacks {
			want = append(want, "speculative callable_argument Use "+cb)
		}
		for _, typ := range tc.receivers {
			want = append(want, "speculative interface_argument Use "+typ+".Send")
		}
		docs := []cg.Document{
			document("api/use.go", "package api;type Sink interface{Send()};type Handler func();func Use"+tc.signature+"{f();s.Send()}"),
			document("app/setup.go", `package app;import "example.org/api"
type A struct{};func(A)Send(){}
type B struct{};func(B)Send(){}
func values(int)[]int{return nil}
func get(int)uint8{return 0};func flag(int)bool{return true}
func Run(){};func Other(){}
func Boot(){`+tc.valid+";"+tc.other+"}"),
		}
		out = append(out, fixture{"call-validity", tc.id, docs, want, checkInjection})
	}
	return out
}
