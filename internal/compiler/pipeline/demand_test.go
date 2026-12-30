package pipeline

import (
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +case=A scalar read has no downstream identity consumer. Reading a
// local as a callback, a captured name or an alias still needs a source.
// +link=component://docs/compiler/pipeline.md#分析目标与执行计划
func TestLocalOperandDemand(t *testing.T) {
	const source = `import {send} from "./model"
export function run() {
  let count = 1
  const outer = 1
  const fn = send
  const alias = fn
  const fallback = fn || send
  const capture = () => outer + 1
  alias()
  return count + count
}`
	for _, ext := range []string{".js", ".ts", ".tsx"} {
		path := "app" + ext
		for _, demand := range []bool{false, true} {
			c := startProgram(t, map[string]string{path: source, "model.ts": "export function send() {}"})
			c.Plan.DemandDriven = demand
			for _, step := range c.passes() {
				if err := step.run(t.Context()); err != nil {
					t.Fatal(step.name, err)
				}
			}
			for _, text := range []string{"fn\n", "fn ||", "outer +", "count +"} {
				start := strings.Index(source, text)
				at := ir.Span{Start: start, End: start + len(strings.Fields(text)[0])}
				_, bound := c.Resolution.Names[ir.SourceLocation{Path: path, Span: at}]
				if bound != (!demand || text != "count +") {
					t.Fatalf("%s demand=%v operand %q bound=%v", path, demand, text, bound)
				}
				if text == "count +" {
					if _, tracked := c.Index.Reaching[path].Uses[at]; tracked != bound {
						t.Fatalf("scalar definition tracked=%v bound=%v", tracked, bound)
					}
				}
			}
			calls := callUses(c.Graph, path)
			if len(calls) != 1 || len(calls[0].Bindings) != 1 || calls[0].Bindings[0].Target.Path != "model.ts" {
				t.Fatalf("lost alias at %s demand=%v: %+v", path, demand, calls)
			}
		}
	}
}

// +case=Only a standalone read can stop before typing its receiver. A local
// property and a dictionary key must still carry a value to a remote method.
// +link=component://docs/compiler/pipeline.md#成员读取的推导需求
func TestMemberReadDemand(t *testing.T) {
	const app = `import { Row, table, make } from "./model"
interface Panel { current: Row; title: string }
export function show(ignored: Panel, panel: Panel) {
  ignored.title
  panel.current.save()
  table.anyKey.save()
  make().remote
}`
	const model = `export class Row { save() {} }
export const table: { [key: string]: Row } = {}
export function make() { return { remote: 1 } }`
	for _, ext := range []string{".tsx", ".ts"} {
		path := "app" + ext
		for _, demand := range []bool{true, false} {
			c := startProgram(t, map[string]string{path: app, "model.ts": model})
			c.Plan.DemandDriven = demand
			for _, step := range c.passes() {
				if err := step.run(t.Context()); err != nil {
					t.Fatalf("%s: %v", step.name, err)
				}
			}
			at := func(token string) ir.Span {
				start := strings.LastIndex(app, token)
				return ir.Span{Start: start, End: start + len(token)}
			}
			if _, ok := c.Values.Lookup(ir.ExpressionKey{Path: path, Span: at("ignored")}); ok == demand {
				t.Fatalf("%s demand=%t: standalone receiver evaluated=%t", path, demand, ok)
			}
			for _, name := range []string{"current", "anyKey", "remote"} {
				if !c.Selections[ir.SourceLocation{Path: path, Span: at(name)}].Known {
					t.Fatalf("missing proof for %s, demand=%t", name, demand)
				}
			}
			for _, u := range c.Uses[path] {
				if _, _, span := u.Syntax(c.Scope.Files[path]); demand && span == at("title") {
					t.Fatalf("unrequested read became a use: %+v", u)
				}
			}
			calls, fields := 0, 0
			for _, e := range c.Index.Edges {
				if e.Target.Path != "model.ts" || e.Source.Path != path {
					continue
				}
				switch e.RelationKind {
				case pkg.Calls:
					calls++
				case pkg.Reads:
					if e.Span == at("remote") {
						fields++
					}
				}
			}
			if calls != 3 || fields != 1 {
				t.Fatalf("demand=%t calls=%d literal targets=%d", demand, calls, fields)
			}
		}
	}
}

// +case=An unrelated matching name can only require lookup. It cannot
// authorize a binding. A mixed site keeps both local and remote targets.
// +link=component://docs/compiler/pipeline.md#成员读取的推导需求
func TestMemberDemandAcrossDocuments(t *testing.T) {
	const app = `import {Remote} from "./types"
interface Local { label:string }
export function render(item:Local | Remote, other:Local) {
  item.label
  other.foreign
}`
	const types = `export interface Remote { label:string; foreign:number }`
	c := startProgram(t, map[string]string{"app.tsx": app, "types.ts": types})
	c.Plan.DemandDriven = true
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
	}
	targets := map[string]bool{}
	var unresolved bool
	for _, b := range c.Bindings {
		if b.Path != "app.tsx" {
			continue
		}
		r := c.Scope.Files[b.Path].References[b.Reference]
		switch r.Name {
		case "label":
			for _, candidate := range b.Targets {
				targets[candidate.Path] = true
			}
		case "foreign":
			unresolved = b.Reason == "member_not_bound" && len(b.Targets) == 0
		}
	}
	if !targets["app.tsx"] || !targets["types.ts"] || !unresolved {
		t.Fatalf("targets=%v unresolved=%t", targets, unresolved)
	}
}

// +case=Explicit and inferred type arguments select methods in another
// file without building a second signature table for TypeScript.
// +link=component://docs/compiler/analysis.md#按需读取签名
func TestSignatureDemand(t *testing.T) {
	const api = `export class Row { save() {} }
export class Other { store() {} }
export interface Box<T> { item: T }
export interface Spare<T> { other: T }
export function unused<T>(x:Spare<T>): T {throw 0}
export function simple(x: Row | string): Row {throw 0}
export function explicit<T>(x: T): T {throw 0}
export function unwrap<T>(x: Box<T>): T {throw 0}`
	const app = `import { Row, Other, simple, explicit, unwrap } from "./api"
export function run(row: Row, other: Other) {
 simple(row).save()
 explicit<Row>(row).save()
 unwrap({ item: row }).save()
 unwrap({ item: other }).store()
}`
	for _, ext := range []string{".tsx", ".ts"} {
		c := startProgram(t, map[string]string{"app" + ext: app, "api.ts": api})
		c.Plan.DemandDriven = true
		for _, step := range c.passes() {
			if err := step.run(t.Context()); err != nil {
				t.Fatalf("%s: %v", step.name, err)
			}
		}
		if len(c.Preparation.Signatures) != 0 {
			t.Fatal("TypeScript populated shared generic signatures")
		}
		calls := map[string]int{}
		for _, e := range c.Index.Edges {
			if e.RelationKind == pkg.Calls && e.Target.Path == "api.ts" {
				calls[c.Index.Nodes[e.Target].Name]++
			}
		}
		if calls["save"] != 3 || calls["store"] != 1 {
			t.Fatalf("%s: got %v", ext, calls)
		}
	}
}

// +case=A pending alias cannot authorize a generic default. An unrelated,
// unresolved parameter cannot erase evidence for another slot.
// +link=component://docs/compiler/analysis.md#按需读取签名
func TestSignatureInputDependencies(t *testing.T) {
	const api = `export class Row { save() {} }
export class Other { save() {} }
type Wrapped<T> = { item:T }
type Unavailable = Missing
export function select<T=Other>(input: Wrapped<T>):T {throw 0}
export function keep<T>(row:T, meta:Unavailable):T {throw 0}
export function take<T=Other>(f:(v:T)=>void): (v:T)=>void {throw 0}`
	const app = `import { Row, select, keep, take } from "./api"
export function use(row:Row) {
 select({item:row}).save()
 keep(row, missing).save()
 const handler: (v:Row)=>void = take(x=>x.save())
}`
	for _, demand := range []bool{false, true} {
		c := startProgram(t, map[string]string{"app.ts": app, "api.ts": api})
		c.Plan.DemandDriven = demand
		for _, step := range c.passes() {
			if err := step.run(t.Context()); err != nil {
				t.Fatalf("%s: %v", step.name, err)
			}
		}
		var calls int
		for _, e := range c.Index.Edges {
			if e.RelationKind != pkg.Calls || e.Target.Path != "api.ts" || c.Index.Nodes[e.Target].Name != "save" {
				continue
			}
			d := c.Scope.Files[e.Target.Path].Declarations[e.Target.Declaration]
			if c.Scope.Files[e.Target.Path].Declarations[d.Parent].Name != "Row" {
				t.Fatalf("demand=%v default selected at %v", demand, e.Span)
			}
			calls++
		}
		if calls != 3 {
			t.Fatalf("demand=%v got %d calls; gaps=%+v", demand, calls, c.Gaps)
		}
	}
}
