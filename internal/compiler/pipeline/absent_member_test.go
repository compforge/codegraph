package pipeline

import (
	"context"
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +case=Two distinct declared methods and one missing method both block
// fallback to an unrelated local. A plain untyped JS call remains speculative.
// +link=component://docs/compiler/pipeline.md#成员读取的推导需求
func TestUnionMethodFallback(t *testing.T) {
	const model = "export class A {save(){}} export class B {save(){}} export class C {}"
	for _, ext := range []string{".ts", ".tsx", ".js"} {
		path := "app" + ext
		src := "class Decoy { save(){} }\n"
		if ext == ".js" {
			src += "export function run(x){x.save()}"
		} else {
			src += "import type {A,B,C} from './model'; export function run(x:A|B,y:A|C){x.save();y.save()}"
		}
		for _, demand := range []bool{true, false} {
			c := startProgram(t, map[string]string{path: src, "model.ts": model})
			c.Plan.DemandDriven = demand
			for _, step := range c.passes() {
				if err := step.run(t.Context()); err != nil {
					t.Fatal(step.name, err)
				}
			}
			calls := callUses(c.Graph, path)
			if ext == ".js" {
				if len(calls) != 1 || len(calls[0].Bindings) != 1 || calls[0].Bindings[0].Confidence != ir.Speculative || calls[0].Bindings[0].Target.Path != path {
					t.Fatal("lost untyped fallback", calls)
				}
				continue
			}
			if len(calls) != 2 {
				t.Fatal(path, calls)
			}
			for _, call := range calls {
				at := c.Scope.Files[path].Calls[call.Ordinal].CalleeSpan()
				sel := c.Selections[ir.SourceLocation{Path: path, Span: at}]
				if !sel.Known || sel.HasResult() || sel.Receiver.Symbol.Anchor.IsDeclaration() || len(call.Bindings) != 0 {
					t.Fatalf("%s demand=%v selection=%+v call=%+v", path, demand, sel, call)
				}
			}
		}
	}
}

// +case=An unrelated method can require a lookup but cannot resolve
// a call on a closed receiver. Unknown types and provider silence stay open.
// +link=component://docs/compiler/pipeline.md#成员读取的推导需求
func TestAbsentMemberProof(t *testing.T) {
	const src = `import type {Closed, Incomplete} from "./model"
class Decoy { missing(){} }
export function run(item:Closed, unknown:unknown, open:Incomplete) {
 item.missing()
 unknown.missing()
 open.missing()
}`
	const model = `export class Closed {}
export interface Incomplete extends MissingBase {}`
	for _, custom := range []bool{false, true} {
		for _, demand := range []bool{true, false} {
			c := startProgram(t, map[string]string{"app.ts": src, "model.ts": model})
			c.Plan.DemandDriven = demand
			calls := 0
			if custom {
				c.Scope.Resolution.Components = map[string]pkg.Component{".": {Root: ".", TypeScriptProvider: func(_ context.Context, _ pkg.ReceiverProject, sites []pkg.MemberSite) (map[pkg.MemberSite]pkg.ReceiverType, error) {
					calls++
					if len(sites) != 3 {
						t.Fatalf("unexpected custom queries: %v", sites)
					}
					return nil, nil
				}}}
			}
			for _, step := range c.passes() {
				if err := step.run(t.Context()); err != nil {
					t.Fatal(step.name, err)
				}
			}
			if (custom && calls != 1) || (!custom && calls != 0) {
				t.Fatal("provider calls", calls)
			}
			for _, name := range []string{"item", "unknown", "open"} {
				start := strings.Index(src, name+".missing") + len(name) + 1
				at := ir.SourceLocation{Path: "app.ts", Span: ir.Span{Start: start, End: start + len("missing")}}
				sel := c.Selections[at]
				if sel.Known != (name == "item" && !custom) || sel.HasResult() {
					t.Fatalf("receiver %s demand=%v custom=%v: %+v", name, demand, custom, sel)
				}
				if sel.Known && sel.Receiver.Symbol.Anchor.Path != "model.ts" {
					t.Fatalf("no admitted receiver: %+v", sel)
				}
			}
			if !custom {
				found := false
				for _, call := range callUses(c.Graph, "app.ts") {
					if c.Scope.Files["app.ts"].Calls[call.Ordinal].Start == strings.Index(src, "item.missing") {
						found = true
						if len(call.Bindings) != 0 {
							t.Fatalf("decoy target %+v", call.Bindings)
						}
					}
				}
				if !found {
					t.Fatal("lost call site")
				}
			}
		}
	}
}
