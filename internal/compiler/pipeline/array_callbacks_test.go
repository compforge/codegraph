package pipeline

import (
	"slices"
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +case=The checker resolves both callback results. Passing a function
// to map never creates a direct call to the callback.
// +link=component://docs/compiler/analysis.md#回调返回类型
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
	named := ir.SourceLocation{Path: "app.ts", Span: span("project")}
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		switch step.name {
		case "inference":
			if len(c.Calls) != 0 || len(c.Resolution.Callables) != 0 {
				t.Fatal("premature call binding")
			}
			for _, start := range []int{strings.Index(src, "save"), strings.LastIndex(src, "save")} {
				checkSourceMember(t, c, "app.ts", start, "api.ts", "Row", "save")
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
// +link=component://docs/compiler/analysis.md#库签名实例化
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
		files := c.Scope.Files["app.ts"]
		switch step.name {
		case "verify call inputs":
			for _, site := range c.Calls["app.ts"] {
				call := files.Calls[site.Ordinal]
				if call.ComputedReceiver && c.Scope.Resolution.External[files.Path].CallOrigin(call) != pkg.OriginUnknown {
					t.Fatalf("classified computed result before discovery: %+v", call)
				}
			}
		case "calls":
			count := 0
			for _, site := range c.Calls["app.ts"] {
				call := files.Calls[site.Ordinal]
				if call.Name != "save" {
					if len(site.Targets) != 0 {
						t.Fatal("repository target on library call", site)
					}
					continue
				}
				count++
				checkSourceMember(t, c, "app.ts", call.NameSpan.Start, "model.ts", "Row", "save")
				if len(site.Targets) != 1 || site.Targets[0].Target != c.Selections[ir.SourceLocation{Path: "app.ts", Span: call.NameSpan}].Members[0].Ref {
					t.Fatal("wrong save target", site)
				}
			}
			if count != 2 {
				t.Fatalf("save calls: %d", count)
			}
		case "discover uses":
			// The checker classifies computed receivers at their selector.
			// The prepare discovery step combines that evidence with the lexical origin.
			counts := map[string]int{}
			for _, use := range c.Uses["app.ts"] {
				if use.Form != pkg.Calls {
					continue
				}
				call := files.Calls[use.Ordinal]
				counts[call.Name]++
				if use.Status != pkg.StatusResolved {
					t.Fatalf("unresolved %s: %+v", call.Name, use)
				}
				if call.Name == "save" {
					if use.Origin != pkg.OriginRepository || len(use.Bindings) != 1 || use.Bindings[0].Target.Path != "model.ts" {
						t.Fatal(use)
					}
				} else if use.Origin != pkg.OriginBuiltin || len(use.Bindings) != 0 {
					t.Fatalf("library call %s: %+v", call.Name, use)
				}
			}
			if len(counts) != 4 || counts["values"] != 2 || counts["map"] != 1 || counts["find"] != 1 || counts["save"] != 2 {
				t.Fatal(counts)
			}
			return
		}
	}
	t.Fatal("missing use discovery")
}

// +case=Each read depends on its own insertions. A pending element does
// not erase array shape or allow a partial element proof.
// +link=component://docs/compiler/analysis.md#数组元素类型
func TestArrayInsertionInputs(t *testing.T) {
	const src = `import {make} from "./api"
export function run(){
    const items = []
    items.push(make())
    items[0].save()
    items.unshift(missing())
    items[1].save()
}`
	c := startProgram(t, map[string]string{"app.ts": src, "api.ts": "export class Row {save(){}}; export function make(){return new Row()}"})
	key := func(token string, width int) ir.ExpressionKey {
		start := strings.Index(src, token)
		return ir.ExpressionKey{Path: "app.ts", Span: ir.Span{Start: start, End: start + width}}
	}
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatal(step.name, err)
		}
		if step.name != "inference" {
			continue
		}
		first, _ := c.Values.Lookup(key("items[0]", len("items")))
		later, _ := c.Values.Lookup(key("items[1]", len("items")))
		makeCall := key("make()", len("make()"))
		unknown := key("missing()", len("missing()"))
		if len(first.Types) != 1 || first.Types[0].Symbol.Anchor.Path != "api.ts" || !slices.Equal(first.Types[0].Layers, []ir.TypeLayer{ir.ArrayLayer}) || !slices.Equal(first.Inputs, []ir.ExpressionKey{makeCall}) {
			t.Fatalf("first load: %+v", first)
		}
		if len(later.Types) != 1 || later.Types[0].Intrinsic != ir.Unknown || !slices.Equal(later.Types[0].Layers, []ir.TypeLayer{ir.ArrayLayer}) || !slices.Contains(later.Inputs, makeCall) || !slices.Contains(later.Inputs, unknown) {
			t.Fatalf("later load: %+v", later)
		}
		return
	}
	t.Fatal("missing inference")
}

// +case=Inline declaration arguments survive the outer Promise and
// supply independent model slots to iteration and callback signatures.
// +link=component://docs/frontend/typescript.md#声明环境
func TestDeclarationCollectionOperands(t *testing.T) {
	const src = `async function run(){
  const rows = await load()
  rows.forEach((item, key) => item.label.trim() + key.trim());
  [...rows.values()].map(entry => entry.label.trim())
}`
	c := inferDeclarationContext(t, src, ".", &pkg.TypeScriptDeclarations{
		Globals: map[string]pkg.DeclarationBinding{"load": {Call: "Promise<Map<string,row>>"}},
		Types:   map[string]pkg.DeclarationMembers{"row": {Properties: map[string]string{"label": "string"}}},
	})
	at := func(text string) ir.Span {
		start := strings.Index(src, text)
		return ir.Span{Start: start, End: start + len(text)}
	}
	got := c.Values.Read(ir.ExpressionKey{Path: "use.ts", Span: at("load()")})
	if len(got) != 1 || !slices.Equal(got[0].Layers, []ir.TypeLayer{ir.PromiseLayer}) || got[0].Application.Path != "" ||
		len(got[0].Operands) != 2 || got[0].Operands[0].Intrinsic != ir.String || got[0].Operands[1].DeclarationID() != "row" {
		t.Fatalf("application: %+v", got)
	}
	for name, want := range map[string]ir.IntrinsicType{"entry": ir.DeclaredIntrinsic("row"), "item": ir.DeclaredIntrinsic("row"), "key": ir.String} {
		param := c.Values.Read(ir.ExpectedTypeKey("use.ts", at(name)))
		if len(param) != 1 || param[0].Intrinsic != want || len(param[0].Layers) != 0 {
			t.Errorf("%s: %+v", name, param)
		}
	}
}
