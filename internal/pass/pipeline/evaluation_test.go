package pipeline

import (
	"slices"
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=Signatures keep a forward return query symbolic. The first use
// subscribes to the inferred result without dispatching the queried function.
// +link=component://docs/analysis.md#类型求值
func TestDeferredTypeEvaluation(t *testing.T) {
	const api = `import { Row } from "./model"
export function read(): ReturnType<typeof build> { throw 0 }
export function build() { return new Row() }`
	const app = `import { read } from "./api"
export function run() { read().save() }`
	c := startProgram(t, map[string]string{"app.ts": app, "api.ts": api, "model.ts": "export class Row { save() {} }"})
	start := strings.LastIndex(api, "build")
	result := ir.ResultKey("api.ts", ir.Span{Start: start, End: start + len("build")})
	var ref ir.Ref
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		switch step.name {
		case "signatures":
			for id := range c.Signatures {
				if id.Path == "api.ts" && c.Scope.Files[id.Path].Declarations[id.Declaration].Name == "read" {
					ref = id
				}
			}
			sig := c.Signatures[ref]
			if len(sig.Results) != 1 || sig.Results[0].Expression == nil || sig.Results[0].Expression.Operator != ir.ReturnType {
				t.Fatalf("signature: %+v", sig)
			}
			if _, ok := c.Values.Lookup(result); ok {
				t.Fatal("premature return inference")
			}
		case "inference":
			start := strings.Index(app, "read()")
			value, ok := c.Values.Lookup(ir.ExpressionKey{Path: "app.ts", Span: ir.Span{Start: start, End: start + len("read()")}})
			if !ok || len(value.Types) != 1 || value.Types[0].Symbol.Anchor.Path != "model.ts" || !slices.Contains(value.Inputs, result) {
				t.Fatalf("resolved: %+v", value)
			}
			if len(c.Calls) != 0 || c.Signatures[ref].Results[0].Expression == nil {
				t.Fatal("query changed dispatch or signature")
			}
			return
		}
	}
	t.Fatal("missing inference pass")
}

// +case=Only the guarded use loses undefined. The inferred property and
// the alias retain both alternatives before dispatch.
// +link=component://docs/analysis.md#对象字面量
func TestWidenedPropertyBeforeDispatch(t *testing.T) {
	const app = `import {Row} from "./model"
export function run(flag:boolean,row:Row){
 const x = flag ? {item:row} : {}
 const saved = x.item
 saved.save()
 saved?.save()
}`
	c := startProgram(t, map[string]string{"app.ts": app, "model.ts": "export class Row { save(){} }"})
	key := func(text, name string) ir.ExpressionKey {
		start := strings.Index(app, text)
		return ir.ExpressionKey{Path: "app.ts", Span: ir.Span{Start: start, End: start + len(name)}}
	}
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if step.name != "inference" {
			continue
		}
		for _, site := range []ir.ExpressionKey{key("x.item", "x.item"), key("saved.save", "saved")} {
			ts := c.Values.Read(site)
			if len(ts) != 1 || ts[0].Compound == nil || ts[0].Compound.Kind != ir.Union {
				t.Fatalf("%v: %+v", site, ts)
			}
			parts := ts[0].Compound.Parts
			if len(parts) != 2 || parts[0].Symbol.Anchor.Path != "model.ts" || parts[1].Intrinsic != ir.Undefined {
				t.Fatal(parts)
			}
		}
		guarded := key("saved?", "saved")
		if ts := c.Values.Read(guarded); len(ts) != 1 || ts[0].Symbol.Anchor.Path != "model.ts" || ts[0].Compound != nil || len(c.Calls) != 0 {
			t.Fatalf("guarded: %+v, calls: %d", ts, len(c.Calls))
		}
		return
	}
	t.Fatal("missing inference pass")
}
