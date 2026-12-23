// Run from the CodeGraph checkout under test. See roles/verifier/ROLE.md.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"

	cg "github.com/compforge/codegraph"
)

type sample struct {
	Input                           string
	Missing, Unexpected, Confidence []string
	Added, Resolved                 []string
}

type total struct {
	Cases, Passed                   int
	Missing, Unexpected, Confidence int
	Improved, Regressed             int
}

type report struct {
	Totals  map[string]*total
	Results map[string]sample
}

func main() {
	base := flag.String("base", "", "JSON report for the same cases and inputs")
	flag.Parse()
	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	var before report
	if *base != "" {
		data, err := os.ReadFile(*base)
		if err != nil {
			fail(err)
		}
		if err := json.Unmarshal(data, &before); err != nil {
			fail(err)
		}
	}
	current := report{map[string]*total{}, map[string]sample{}}
	regressed := false
	cases := append(append(ordinary(), nested()...), merged()...)
	cases = append(cases, methods()...)
	for _, f := range append(cases, genericCalls()...) {
		data, err := json.Marshal([]any{f.docs, f.expected})
		if err != nil {
			fail(err)
		}
		input := fmt.Sprintf("%x", sha256.Sum256(data))
		for _, level := range []cg.AnalysisLevel{cg.O1, cg.O2} {
			group := f.group + "/" + string(level)
			key := group + "/" + f.id
			if _, exists := current.Results[key]; exists {
				fail("duplicate case " + key)
			}
			old := before.Results[key]
			if *base != "" && old.Input != input {
				fail("incompatible baseline case " + key)
			}
			graph, _, err := cg.Build(context.Background(), "probe", f.docs, cg.Options{Level: level, ModulePath: "example.org", Admission: cg.AnalysisAdmission()})
			if err != nil {
				fail(fmt.Errorf("%s: %w", key, err))
			}
			s := f.measure(graph)
			s.Input = input
			if *base != "" {
				s.Added = difference(s, old)
				s.Resolved = difference(old, s)
			}
			current.Results[key] = s
			if current.Totals[group] == nil {
				current.Totals[group] = new(total)
			}
			current.Totals[group].record(s)
			regressed = regressed || len(s.Added) > 0
		}
	}
	if *base != "" && len(current.Results) != len(before.Results) {
		fail("incompatible baseline case set")
	}
	if err := json.NewEncoder(os.Stdout).Encode(current); err != nil {
		fail(err)
	}
	summary, _ := json.Marshal(current.Totals)
	fmt.Fprintln(os.Stderr, string(summary))
	if regressed {
		os.Exit(1)
	}
}

func (t *total) record(s sample) {
	t.Cases++
	if len(s.Missing)+len(s.Unexpected)+len(s.Confidence) == 0 {
		t.Passed++
	}
	t.Missing += len(s.Missing)
	t.Unexpected += len(s.Unexpected)
	t.Confidence += len(s.Confidence)
	if len(s.Resolved) > 0 {
		t.Improved++
	}
	if len(s.Added) > 0 {
		t.Regressed++
	}
}

func fail(err any) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(2)
}

// Compare findings as multisets. Fixing one target does not offset
// losing another, even when both revisions fail the same case.
func difference(a, b sample) []string {
	var out []string
	compare := func(kind string, now, old []string) {
		counts := map[string]int{}
		for _, v := range old {
			counts[v]++
		}
		for _, v := range now {
			if counts[v] == 0 {
				out = append(out, kind+" "+v)
			} else {
				counts[v]--
			}
		}
	}
	compare("missing", a.Missing, b.Missing)
	compare("unexpected", a.Unexpected, b.Unexpected)
	compare("confidence", a.Confidence, b.Confidence)
	return out
}

type fixture struct {
	group, id string
	docs      []cg.Document
	expected  []string
}

func (f fixture) measure(graph *cg.Graph) sample {
	switch f.group {
	case "contracts", "dispatch", "callbacks", "generic-dispatch":
		return f.measureMethods(graph)
	}
	var s sample
	seen := map[string]bool{}
	for _, edge := range graph.Relations() {
		if edge.Location.Path != f.docs[0].Path || edge.Kind != cg.Calls && edge.Kind != cg.Reads {
			continue
		}
		n, _ := graph.Node(edge.Target)
		switch n.Name {
		case "Save", "Name", "Call", "Code":
		default:
			continue
		}
		target := fmt.Sprintf("%s %s %s", edge.Kind, n.Location.Path, n.QualifiedName)
		expected := slices.Contains(f.expected, target)
		if !expected || seen[target] {
			s.Unexpected = append(s.Unexpected, target)
		}
		seen[target] = true
		if expected && edge.Confidence != cg.Constrained {
			s.Confidence = append(s.Confidence, fmt.Sprint(target, " ", edge.Confidence))
		}
	}
	for _, want := range f.expected {
		if !seen[want] {
			s.Missing = append(s.Missing, want)
		}
	}
	slices.Sort(s.Unexpected)
	slices.Sort(s.Confidence)
	return s
}

func document(path, source string) cg.Document {
	return cg.Document{Path: path, Content: []byte(source)}
}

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
					fixtures = append(fixtures, fixture{"ordinary", id, []cg.Document{call, fac, model}, expected})
				}
			}
		}
	}
	return fixtures
}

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
	return fixture{"nested", id, docs, expected}
}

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
					fixtures = append(fixtures, fixture{"merged", id, []cg.Document{app, fac, model}, expected})
				}
			}
		}
	}
	return fixtures
}

// Vary one part of the method set at a time. The call through Service
// and the additional candidate from an observed injection are independent.
func methods() []fixture {
	var out []fixture
	for _, tc := range []struct {
		name, required, provided, extra string
		pointer, embedded, promoted     bool
		basis                           string
	}{
		{name: "value", required: "int", provided: "int", basis: "value_method_set"},
		{name: "pointer", required: "int", provided: "int", pointer: true, basis: "pointer_method_set"},
		{name: "embedded", required: "int", provided: "int", embedded: true, basis: "value_method_set"},
		{name: "promoted", required: "int", provided: "int", promoted: true, basis: "value_method_set"},
		{name: "alias", required: "[]Alias", provided: "[]int", basis: "value_method_set"},
		{name: "composite", required: "[]int", provided: "[]string"},
		{name: "missing-other", required: "int", provided: "int", extra: ";Close()"},
		{name: "variadic", required: "...int", provided: "[]int"},
		{name: "partial", required: "[]Missing", provided: "[]Missing", basis: "method_name_set"},
	} {
		contract, origin := "type Service interface{Run("+tc.required+")"+tc.extra+"}", "Service.Run"
		if tc.embedded {
			contract = "type Base interface{Run(int)};type Service interface{Base}"
			origin = "Base.Run"
		}
		recv, impl := "Worker", "type Worker struct{}"
		if tc.promoted {
			recv, impl = "Unit", "type Unit struct{};type Worker struct{Unit}"
		}
		target := recv + ".Run"
		if tc.pointer {
			recv = "*" + recv
		}
		value := "0"
		if strings.HasPrefix(tc.required, "[]") {
			value = "nil"
		}
		api := document("api/service.go", "package api;type Alias = int;"+contract+";func Use(s Service){s.Run("+value+")}")
		impl += ";func(" + recv + ") Run(" + tc.provided + "){}"
		var expects []string
		if tc.basis == "method_name_set" {
			expects = []string{"speculative method_name_set Worker Service"}
		} else if tc.basis != "" {
			expects = []string{"constrained " + tc.basis + " Worker Service", "constrained method_signature " + target + " " + origin}
			if tc.embedded {
				expects = append(expects, "constrained value_method_set Worker Base")
			}
			if tc.promoted {
				expects = append(expects, "constrained value_method_set Unit Service")
			}
		}
		out = append(out, fixture{"contracts", tc.name, []cg.Document{api, document("api/worker.go", "package api;"+impl)}, expects})
		for _, arg := range []string{"Worker{}", "&Worker{}"} {
			expected := []string{"constrained receiver_type Use " + origin}
			if tc.embedded {
				expected[0] = "constrained inherited_method Use " + origin
			}
			if tc.basis == "value_method_set" || tc.pointer && strings.HasPrefix(arg, "&") {
				expected = append(expected, "speculative interface_argument Use "+target)
			}
			docs := []cg.Document{api, document("main/worker.go", "package main;"+impl), document("main/main.go", "package main;import \"example.org/api\";func Setup(){api.Use("+arg+")}")}
			out = append(out, fixture{"dispatch", tc.name + "/" + arg, docs, expected})
		}
	}
	return out
}

func (f fixture) measureMethods(g *cg.Graph) sample {
	var result sample
	want := map[string]string{}
	for _, w := range f.expected {
		confidence, target, _ := strings.Cut(w, " ")
		want[target] = confidence
	}
	for _, edge := range g.Relations() {
		if f.group == "contracts" && edge.Kind != cg.Implements || f.group != "contracts" && (edge.Kind != cg.Calls || edge.Location.Path != f.docs[0].Path) {
			continue
		}
		from, _ := g.Node(edge.Source)
		to, _ := g.Node(edge.Target)
		basis := ""
		if len(edge.Evidence) == 1 {
			basis = edge.Evidence[0].Basis
		}
		key := basis + " " + from.QualifiedName + " " + to.QualifiedName
		if (f.group == "callbacks" || f.group == "generic-dispatch") && edge.Confidence == cg.Speculative {
			if len(edge.Evidence) != 1 || edge.Evidence[0].Location == nil || edge.Evidence[0].Location.Path != f.docs[1].Path {
				key += " wrong injection site"
			}
		}
		if confidence, ok := want[key]; !ok {
			result.Unexpected = append(result.Unexpected, key)
		} else if string(edge.Confidence) != confidence {
			result.Confidence = append(result.Confidence, key+" "+string(edge.Confidence))
		}
		delete(want, key)
	}
	for target := range want {
		result.Missing = append(result.Missing, target)
	}
	slices.Sort(result.Missing)
	slices.Sort(result.Unexpected)
	slices.Sort(result.Confidence)
	return result
}

// The caller also supplies a namesake to a different function. Only the
// intended slot may feed an open receiver, even with identical method sets.
func genericCalls() []fixture {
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
		out = append(out, fixture{"callbacks", tc.id, docs, expected})
	}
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
			out = append(out, fixture{"generic-dispatch", tc.id + inst, docs, expected})
		}
	}
	return out
}
