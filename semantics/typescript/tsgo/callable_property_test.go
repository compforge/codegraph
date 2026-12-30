package tsgo_test

import (
	"slices"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=A factory returns a dependency API whose operations can be declared as
// properties or synthesized by a finite mapping. Only the factory and argument
// calls have repository endpoints.
// +link=component://docs/frontend/typescript.md#编译器提供的接收者类型
func TestDependencyCallableProperties(t *testing.T) {
	const src = `import {open, payload} from "./factory"
export function run() {
 open().send(payload())
 const client = open()
 client.send("data")
}`
	for _, shape := range []string{
		"{send: Handler}",
		"{send: (data: string) => void}",
		"Record<Key, Handler>",
		"Base & Record<Key, Handler>",
	} {
		t.Run(shape, func(t *testing.T) {
			for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
				g, report := buildClient(t, shape, src, level)
				if len(report.Gaps()) != 0 {
					t.Errorf("%s unexpected diagnostics: %+v", level, report.Gaps())
				}
				var calls []string
				for _, r := range g.Relations() {
					if r.Kind == cg.Calls {
						target, _ := g.Node(r.Target)
						if target.Location == nil || target.Location.Path != "factory.ts" || r.Location.Path != "client.ts" {
							t.Fatalf("unexpected endpoint %+v", target)
						}
						calls = append(calls, target.Name)
					}
				}
				slices.Sort(calls)
				if !slices.Equal(calls, []string{"open", "open", "payload"}) {
					t.Fatalf("%s calls %v", level, calls)
				}
			}
		})
	}
}

// +case=An external signature alone cannot justify a call after a write,
// an invalid invocation or a choice between local and external receivers.
func TestDependencyCallableGaps(t *testing.T) {
	for _, tc := range []struct{ shape, statement string }{
		{"Record<Key, Handler>", `open().send(42)`},
		{"{send: Handler}", `const c:Client={send:replacement}; identity(c).send("data")`},
		{"{kind:'client',send:Handler}", `const c = flag ? open() : other(); c.send("data")`},
		{"{send: Handler}", `function local():Client{return {send:replacement}}; local().send("data")`},
		{"{send: Handler}", `function local():Client{return flag ? open() : {send:replacement}}; local().send("data")`},
		{"{send: Handler}", `function local():Client{return local()}; local().send("data")`},
		{"{send: Handler}", `function local():Client{const client=open(); client.send=replacement;return client}; local().send("data")`},
		{"Record<Key, Handler>", `const c=open(); const alias=c; alias.send=replacement; c.send("data")`},
		{"Record<Key, Handler>", `open().missing("data")`},
		{"Record<string, Handler>", `open().send("data")`},
		{"Partial<Record<Key, Handler>>", `open().send("data")`},
		{"Record<Key, Handler>", `const c = open(); c.send = replacement; c.send("data")`},
		{"{send: Handler}", `const c = open(); c.send = replacement; c.send("data")`},
		{"Record<Key, Handler>", `const c = flag ? open() : {send: replacement}; c.send("data")`},
		{"Record<Key, Handler>", `const c: Client = {send: replacement}; c.send("data")`},
	} {
		src := `import {open} from "./factory"
import {identity, other, type Client} from "transport"
export function run(flag: boolean, replacement: (data:string)=>void) { ` + tc.statement + " }"
		_, report := buildClient(t, tc.shape, src, analysis.O2)
		if !slices.ContainsFunc(report.Gaps(), func(d cg.Diagnostic) bool {
			return d.Relation == cg.Calls && (d.Message == "send" || d.Message == "missing")
		}) {
			t.Errorf("%s: %s lost gap: %+v", tc.shape, tc.statement, report.Gaps())
		}
	}
}

// +case=A known replacement retains its repository edge. A write to a
// different key does not change the original member.
func TestDependencyCallableReplacement(t *testing.T) {
	const src = `import {open, replace} from "./factory"
export function run() {
 const client=open()
 client.send=replace
 client.send("data")
 client.receive("data")
}`
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		g, report := buildClient(t, "Record<Key, Handler>", src, level)
		for _, d := range report.Gaps() {
			if d.Relation == cg.Calls {
				t.Errorf("%s: %+v", level, d)
			}
		}
		var targets []string
		for _, r := range g.Relations() {
			if r.Kind == cg.Calls {
				target, _ := g.Node(r.Target)
				targets = append(targets, target.Name)
			}
		}
		slices.Sort(targets)
		if !slices.Equal(targets, []string{"open", "replace"}) {
			t.Errorf("%s: calls %v", level, targets)
		}
	}
}

func buildClient(t *testing.T, shape, src string, level analysis.Level) (*cg.Graph, analysis.GraphReport) {
	t.Helper()
	lib := `type Key = "send" | "receive"
interface Handler { (data:string):void }
interface Base { version:string }
export type Client = ` + shape + `
export declare function identity<T>(value:T):T
export declare function other():{kind:'other',send:Handler}
export declare function current():Client | undefined
export declare function connect():Client`
	project := cg.TypeScriptLibrary{Files: map[string]string{"transport/index.d.ts": lib}}
	c := cg.Component{Root: ".", TypeScriptLibrary: &project, TypeScriptDeclarations: &cg.TypeScriptDeclarations{Modules: map[string]map[string]cg.DeclarationBinding{
		"transport": {
			"identity": {Value: "?", Call: "?"}, "other": {Value: "?", Call: "?"},
			"current": {Value: "?", Call: "?"}, "connect": {Value: "?", Call: "?"}, "Client": {Type: "?"},
		},
	}}}
	g, r, err := cg.Analyze(t.Context(), "client", []cg.Document{
		{Path: "factory.ts", Content: []byte(`import {connect, current, type Client} from "transport"
const fallback = connect()
export function open(flag?:boolean):Client {return flag ? connect() : (current() ?? fallback)}
export function replace(data:string){}
export function payload(){return "body"}`)},
		{Path: "client.ts", Content: []byte(src)},
	}, cg.Options{Level: level, Components: []cg.Component{c}})
	if err != nil {
		t.Fatal(err)
	}
	return g, r
}
