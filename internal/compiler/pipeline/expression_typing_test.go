package pipeline

import (
	"slices"
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

// +case=The target of an assertion and the operand of a contextual
// constraint are distinct solver inputs. Tuple slots stay demand-driven.
// +link=component://docs/compiler/analysis.md#表达式类型
func TestExpressionTypingInputs(t *testing.T) {
	const src = `import { Row, Other, first } from "./model"
export function run(raw: unknown) {
  const asserted = <Row>raw
  asserted.save()
  const checked = first() satisfies Row | Other
  checked.save()
  const pair = [raw, first()] as const
  pair[1].save()
}`
	const model = `export class Row {save(){}}
export class Other {save(){}}
export function first(): Row {throw 0}`
	c := startProgram(t, map[string]string{"app.ts": src, "model.ts": model})
	key := func(s string) ir.ExpressionKey {
		start := strings.Index(src, s)
		return ir.ExpressionKey{Path: "app.ts", Span: ir.Span{Start: start, End: start + len(s)}}
	}
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatal(step.name, err)
		}
		if step.name != "inference" {
			continue
		}
		asserted := key("<Row>raw")
		target := asserted
		target.Role = ir.TypeArgument
		checked := key("first() satisfies Row | Other")
		for _, tc := range []struct{ site, source ir.ExpressionKey }{
			{asserted, target}, {checked, key("first()")},
		} {
			fact, ok := c.Values.Lookup(tc.site)
			if !ok || !slices.Contains(fact.Inputs, tc.source) || len(fact.Types) != 1 || c.Index.Entities[fact.Types[0].Symbol.Anchor].Name != "Row" {
				t.Fatalf("expression %v: %+v", tc.site, fact)
			}
		}
		slot := key("[raw, first()]")
		slot.Role = ir.TypeArgument
		if _, ok := c.Values.Lookup(slot); ok {
			t.Fatal("unselected position evaluated")
		}
		slot.Slot = 1
		if values := c.Values.Read(slot); len(values) != 1 || c.Index.Entities[values[0].Symbol.Anchor].Name != "Row" {
			t.Fatalf("second position: %+v", values)
		}
		return
	}
	t.Fatal("missing inference pass")
}

// +case=An update keeps its entry and step as inputs, without depending
// on itself. Selecting join demands only the outer array of a library result.
// +link=component://docs/compiler/analysis.md#表达式类型
func TestNumericAndArrayInputs(t *testing.T) {
	const src = `export function run(rows: string[], step: number) {
  for (let i = 0; i < rows.length; i += step) rows[i + 1].trim()
  rows.map(x => missing(x)).join().trim()
}`
	c := startProgram(t, map[string]string{"app.ts": src})
	key := func(text string) ir.ExpressionKey {
		start := strings.LastIndex(src, text)
		if start < 0 {
			t.Fatal(text)
		}
		return ir.ExpressionKey{Path: "app.ts", Span: ir.Span{Start: start, End: start + len(text)}}
	}
	for _, pass := range c.passes() {
		if err := pass.run(t.Context()); err != nil {
			t.Fatal(pass.name, err)
		}
		if pass.name != "inference" {
			continue
		}
		update := key("i += step")
		fact, ok := c.Values.Lookup(update)
		if !ok || len(fact.Types) != 1 || fact.Types[0].Intrinsic != ir.Number || !slices.Contains(fact.Inputs, key("0")) || !slices.Contains(fact.Inputs, key("step")) || slices.Contains(fact.Inputs, update) {
			t.Fatalf("update inputs: %+v", fact)
		}
		mapped := key("rows.map(x => missing(x))")
		if _, ok := c.Values.Lookup(mapped); ok {
			t.Fatal("requested unresolved mapper result for join")
		}
		mapped.Role = ir.ArrayReceiver
		if got := c.Values.Read(mapped); len(got) != 1 || got[0].Intrinsic != ir.Unknown || !slices.Equal(got[0].Layers, []ir.TypeLayer{ir.ArrayLayer}) {
			t.Fatalf("array receiver: %+v", got)
		}
		return
	}
	t.Fatal("missing inference pass")
}

// +case=Each segment of a qualified type keeps its own lookup space and
// the complete source range of the preceding path.
// +link=component://docs/frontend/typescript.md#可见性与类型关系
func TestQualifiedTypeSpaces(t *testing.T) {
	const src = `import type * as lib from "./model"
type T = lib.State.Ready
type V = typeof lib.State.Ready`
	c := startProgram(t, map[string]string{"app.ts": src, "model.ts": "export enum State { Ready }"})
	f := c.Scope.Files["app.ts"]
	var spaces []ir.BindingSpace
	var receivers []string
	for _, r := range f.References {
		if r.Start < strings.Index(src, "type T") {
			continue
		}
		spaces = append(spaces, r.Space())
		span := f.MemberReceivers[r.Span]
		receivers = append(receivers, src[span.Start:span.End])
	}
	if !slices.Equal(spaces, []ir.BindingSpace{ir.NamespaceSpace, ir.NamespaceSpace, ir.TypeSpace, ir.ValueSpace, ir.ValueSpace, ir.ValueSpace}) ||
		!slices.Equal(receivers, []string{"", "lib", "lib.State", "", "lib", "lib.State"}) {
		t.Fatalf("spaces %v, receivers %q", spaces, receivers)
	}
}

// +case=The semantic graph knows the adopted payload before finalization.
// Cleanup does not contribute a second type argument.
// +link=component://docs/compiler/analysis.md#库签名实例化
func TestPromiseResultInputs(t *testing.T) {
	const src = `import {load} from "./api"
export async function run() {
  const value=await load().then(async row=>row).finally(()=>missing())
  value.save()
}`
	c := startProgram(t, map[string]string{"app.ts": src, "api.ts": "export class Row{save(){}}; export function load():Promise<Row>{throw 0}"})
	key := func(s string) ir.ExpressionKey {
		start := strings.Index(src, s)
		return ir.ExpressionKey{Path: "app.ts", Span: ir.Span{Start: start, End: start + len(s)}}
	}
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatal(step.name, err)
		}
		if step.name != "inference" {
			continue
		}
		mapped := key("load().then(async row=>row)")
		cleanup := key("load().then(async row=>row).finally(()=>missing())")
		slot := mapped
		slot.Role = ir.TypeArgument
		for _, site := range []ir.ExpressionKey{mapped, cleanup, slot} {
			f, ok := c.Values.Lookup(site)
			if !ok || len(f.Types) != 1 || c.Index.Entities[f.Types[0].Symbol.Anchor].Name != "Row" {
				t.Fatalf("result %v: %+v", site, f)
			}
			if site == slot && len(f.Types[0].Layers) != 0 || site != slot && !slices.Equal(f.Types[0].Layers, []ir.TypeLayer{ir.PromiseLayer}) {
				t.Fatalf("layers %v: %+v", site, f.Types)
			}
			if site == mapped && !slices.Contains(f.Inputs, slot) {
				t.Fatalf("missing callback result: %+v", f.Inputs)
			}
		}
		cleanup.Role = ir.TypeArgument
		if _, ok := c.Values.Lookup(cleanup); ok {
			t.Fatal("cleanup supplied a type argument")
		}
		return
	}
	t.Fatal("missing inference pass")
}
