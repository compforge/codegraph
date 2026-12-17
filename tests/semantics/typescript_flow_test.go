package semantics_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
)

// +case=Only the guarded lexical binding can supply an instance method.
// +link=component://docs/compiler.md
func TestTypeScriptFlow(t *testing.T) {
	for _, ext := range []string{"ts", "tsx"} {
		for _, tc := range []struct {
			name, body string
			want       []int
		}{
			{"branch", "if (x instanceof Event) { x.send() } else { x.send() } x.send()", []int{0}},
			{"negative", "if (!(x instanceof Event)) return; x.send()", []int{0}},
			{"throw", "if (!(x instanceof Event)) throw 0; x.send()", []int{0}},
			{"ternary", "return x instanceof Event ? x.send() : x.send()", []int{0}},
			{"and", "return x instanceof Event && x.send()", []int{0}},
			{"or", "return !(x instanceof Event) || x.send()", []int{0}},
			{"qualified", "if (x instanceof events.Message) x.send()", []int{0}},
			{"write", "if (x instanceof Event) { x.send(); x = y; x.send() }", []int{0}},
			{"join", "if (x instanceof Event) { if(flag) x = y; x.send() }", nil},
			{"nested scope", "if (x instanceof Event) { { let x: unknown; x.send() } x.send() }", []int{1}},
			{"independent body", "if (x instanceof Event) { function later() { x.send() } x.send() }", []int{1}},
			{"type only", "if (x instanceof OnlyType) x.send()", nil},
			{"shadow class", "{ let Event: any; if(x instanceof Event) x.send() }", nil},
			{"unknown flow", "if(x instanceof Event) {while(flag){x = y} x.send()}", nil},
			{"both arms", "if(flag) { if(!(x instanceof Event)) return } else if (!(x instanceof Event)) return; x.send()", []int{0}},
		} {
			t.Run(ext+"/"+tc.name, func(t *testing.T) {
				const head = "import { Message as Event } from './model'; import * as events from './model'; import type { Message as OnlyType } from './model'; export function use(x: unknown,y:unknown,flag:boolean) { "
				src := head + tc.body + " }"
				path := "app." + ext
				g, _, err := cg.Build(t.Context(), "flow", []cg.Document{
					{Path: path, Content: []byte(src)},
					{Path: "model.ts", Content: []byte("export class Message { send() {} }")},
				}, cg.Options{})
				if err != nil {
					t.Fatal(err)
				}
				var got []int
				for _, edge := range g.Relations() {
					if edge.Kind != cg.Calls || edge.Location.Path != path {
						continue
					}
					target, _ := g.Node(edge.Target)
					if target.QualifiedName != "Message.send" || edge.Confidence != cg.Constrained {
						t.Fatalf("unexpected call %+v", edge)
					}
					got = append(got, strings.Count(src[:edge.Location.StartByte], "x.send()"))
				}
				slices.Sort(got)
				if !slices.Equal(got, tc.want) {
					t.Fatalf("calls %v, want %v", got, tc.want)
				}
			})
		}
	}
}

// +case=A write inside a block reaches the join unless it shadows the outer variable or exits early.
func TestTypeScriptReachingCalls(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"sequential", "let f = a; f(); f = b; f()", []string{"0:a", "1:b"}},
		{"branch", "let f = a; if(flag) { f = b; f() } f()", []string{"0:b", "1:a", "1:b"}},
		{"both arms", "let f; if(flag) f = a; else f = b; f()", []string{"0:a", "0:b"}},
		{"exit", "let f = a; if(flag) {f = b; return f()} f()", []string{"0:b", "1:a"}},
		{"shadow", "let f = a; { let f = b; f() } f()", []string{"0:b", "1:a"}},
		{"unknown path", "let f = a; if(flag) f = unknown; f()", nil},
		{"uninitialized", "let f; if(flag) f = a; f()", nil},
		{"unmodeled loop", "let f = a; while(flag) { f = b } f()", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const head = "import {a,b} from './model'; export function use(flag:boolean) { "
			src := head + tc.body + " }"
			g, _, err := cg.Build(t.Context(), "reach", []cg.Document{
				{Path: "app.tsx", Content: []byte(src)},
				{Path: "model.ts", Content: []byte("export function a() {} export function b() {}")},
			}, cg.Options{})
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, edge := range g.Relations() {
				if edge.Kind != cg.Calls {
					continue
				}
				target, _ := g.Node(edge.Target)
				if edge.Confidence != cg.Constrained || target.Location.Path != "model.ts" {
					t.Fatalf("unexpected target %+v", edge)
				}
				got = append(got, fmt.Sprintf("%d:%s", strings.Count(src[:edge.Location.StartByte], "f()"), target.Name))
			}
			slices.Sort(got)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("calls %v, want %v", got, tc.want)
			}
		})
	}
}

func TestTSXGuardInJSX(t *testing.T) {
	const src = "import {Message} from './model'; export function View(x:unknown) { return <div>{x instanceof Message ? x.render() : null}</div> }"
	g, _, err := cg.Build(t.Context(), "jsx", []cg.Document{
		{Path: "app.tsx", Content: []byte(src)},
		{Path: "model.ts", Content: []byte("export class Message { render() {} }")},
	}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	rows := query(t, g, "MATCH (:Function {name:'View'})-[:calls]->(m:Method) RETURN m.name AS name", nil)
	if len(rows) != 1 || rows[0]["name"] != "render" {
		t.Fatalf("JSX calls %v", rows)
	}
}

// +case=The receiver of a field read is narrowed only on the continuing path.
func TestTypeScriptNarrowedRead(t *testing.T) {
	const src = "export class Problem { code = 0 } export function code(x:unknown) { if (!(x instanceof Problem)) return; return x.code }"
	g, _, err := cg.Build(t.Context(), "field", []cg.Document{{Path: "app.ts", Content: []byte(src)}}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range g.Relations() {
		if r.Kind != cg.Reads || r.Location.StartByte != strings.LastIndex(src, "code") {
			continue
		}
		target, _ := g.Node(r.Target)
		if target.QualifiedName == "Problem.code" && r.Confidence == cg.Constrained {
			return
		}
	}
	t.Fatal("missing narrowed field read")
}
