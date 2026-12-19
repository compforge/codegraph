package pipeline

import (
	"slices"
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +case=An anonymous callback has its own result key. The array use demands
// that result before dispatch, without adding a call to the callback itself.
// +link=component://docs/analysis.md#回调返回类型
func TestArrayCallbackDependencies(t *testing.T) {
	const src = `import { list, project } from "./api"
export function run() {
  const items = list()
  items.map(unused => unused)
  items.map(x => x.row)[0].save()
  items.map(project)[0].save()
}`
	const api = `export class Row { save() {} }
export interface Entry { row: Row }
export function list(): Entry[] { throw 0 }
export function project(entry: Entry) { return entry.row }`
	c := startProgram(t, map[string]string{"app.ts": src, "api.ts": api})
	span := func(token string) ir.Span {
		start := strings.LastIndex(src, token)
		return ir.Span{Start: start, End: start + len(token)}
	}
	callback := span("x => x.row")
	result := ir.ResultKey("app.ts", callback)
	unused := ir.ResultKey("app.ts", span("unused => unused"))
	named := ir.SourceLocation{Path: "app.ts", Span: span("project")}
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		switch step.name {
		case "control flow":
			fn := c.Flow["app.ts"].Functions[callback]
			if !slices.Equal(fn.Returns, []ir.Span{span("x.row")}) || len(c.Values.Read(result)) != 0 {
				t.Fatal(fn)
			}
		case "callables":
			targets := c.Callables[named].Targets
			if len(targets) != 1 || targets[0].Path != "api.ts" {
				t.Fatal(targets)
			}
		case "inference":
			if _, ok := c.Values.Lookup(unused); ok {
				t.Fatal("unused callback result was evaluated")
			}
			call := ir.ExpressionKey{Path: "app.ts", Span: span("items.map(x => x.row)")}
			slot := call
			slot.Role = ir.TypeArgument
			arg, ok := c.Values.Lookup(slot)
			if !ok || !slices.Contains(arg.Inputs, result) || len(arg.Types) != 1 || len(arg.Types[0].Layers) != 0 {
				t.Fatalf("map type argument: %+v", arg)
			}
			out, ok := c.Values.Lookup(call)
			if !ok || !slices.Contains(out.Inputs, slot) || len(out.Types) != 1 || arg.Types[0].Symbol != out.Types[0].Symbol || !slices.Equal(out.Types[0].Layers, []ir.TypeLayer{ir.ArrayLayer}) {
				t.Fatalf("map: %+v", out)
			}
			body, ok := c.Values.Lookup(result)
			if !ok || len(body.Types) != 1 || body.Types[0].Symbol.Anchor.Path != "api.ts" || body.Types[0].Symbol != out.Types[0].Symbol || len(c.Calls) != 0 {
				t.Fatal(body)
			}
		case "calls":
			for _, call := range c.CandidateCalls(c.Scope.Files["app.ts"]) {
				if call.NameSpan == named.Span || call.NameSpan == callback {
					t.Fatal("callback operand published as direct call", call)
				}
			}
			return
		}
	}
	t.Fatal("missing calls pass")
}

// +case=The library call and array operations remain external. Selecting
// the element reopens repository lookup even when the chain starts at Object.
// +link=component://docs/analysis.md#库签名实例化
func TestLibraryResultBoundary(t *testing.T) {
	const src = `import { Row } from "./model"
export function run(table: Record<string, Row>) {
  Object.values(table).map(x => x)[0].save()
  Object.values(table).find(x => true)?.save()
}`
	c := startProgram(t, map[string]string{"app.ts": src, "model.ts": "export class Row { save() {} }"})
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatal(step.name, err)
		}
		if step.name != "calls" {
			continue
		}
		files := c.Scope.Files["app.ts"]
		count := 0
		for _, call := range files.Calls {
			if call.Name == "save" {
				count++
			}
			if (files.External.CallOrigin(call) == pkg.OriginBuiltin) == (call.Name == "save") {
				t.Fatal(call)
			}
		}
		if count != 2 {
			t.Fatal(count)
		}
		return
	}
	t.Fatal("missing calls pass")
}
