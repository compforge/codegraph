package ecmascript

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=Const assertions preserve the operand's member reference without
// requesting a type named const. Ordinary type assertions still bind.
func TestTSCallConstAssertion(t *testing.T) {
	for _, tc := range []struct{ path, value string }{
		{"app.ts", "<const>[obj.const]"},
		{"app.tsx", "[obj.const] as const"},
	} {
		src := "const a = " + tc.value + "; const b = a as Target"
		f, err := Extract(t.Context(), Facts{Path: tc.path, Source: []byte(src)}, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		var member, typ int
		for _, ref := range f.References {
			switch ref.Name {
			case "const":
				if !ref.Member || ref.Start != strings.Index(src, ".const")+1 {
					t.Fatalf("%s: unexpected reference %+v", tc.path, ref)
				}
				member++
			case "Target":
				if ref.Space() == ir.TypeSpace {
					typ++
				}
			}
		}
		if member != 1 || typ != 1 {
			t.Fatalf("%s: references %+v", tc.path, f.References)
		}
	}
}

// +case=Parameters are visible in default arguments. The body's lexical
// declarations shadow them only inside the body. A var still hoists.
func TestTSCallFunctionBody(t *testing.T) {
	const src = `function run(fn, x = fn()) { const fn=other; {var saved=fn} return fn() }`
	f, err := Extract(t.Context(), Facts{Path: "app.ts", Source: []byte(src)}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	lookup := func(i int) []ir.Binding { return f.Lexical.Lookup("fn", Span{Start: i, End: i + 2}) }
	param, local := lookup(strings.Index(src, "fn()")), lookup(strings.LastIndex(src, "fn()"))
	if len(param) != 1 || param[0].Kind != "parameter" || len(local) != 1 || local[0].NameSite.Start != strings.Index(src, "fn=other") {
		t.Fatal(param, local)
	}
	if len(f.Lexical.Declared(param[0].Scope, "saved", ir.ValueSpace)) != 1 {
		t.Fatal("var did not hoist")
	}
}

// +case=An ordered spread can replace a static key, and a later static
// key still identifies its own written initializer.
func TestTSCallLiteralOrder(t *testing.T) {
	const src = `const obj = {['first']: before, ...copy, ['last']: after}`
	f, err := Extract(t.Context(), Facts{Path: "app.ts", Source: []byte(src)}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Values.Literals) != 1 {
		t.Fatal(f.Values.Literals)
	}
	for _, obj := range f.Values.Literals {
		order, _ := obj.Shape.(literalOrder)
		if len(order) != 3 || !order[1].Spread || src[order[1].Input.Start:order[1].Input.End] != "copy" || order[0].Name != "first" || order[2].Name != "last" {
			t.Fatal(order)
		}
		if obj.Fields["first"].Value.End != 0 || obj.Fields["last"].Value != order[2].Input || src[order[2].Input.Start:order[2].Input.End] != "after" {
			t.Fatal(obj.Fields)
		}
	}
}

// +case=Destructured var escapes a block, catch and switch bindings do not.
// +link=component://docs/compiler/analysis.md#解构与剩余绑定
func TestTSCallBindingSites(t *testing.T) {
	const src = `function process(arg) {
  { var {value: saved} = arg }
  try {} catch ({message: issue}) { use(issue) }
  switch (arg) { case 0: let hidden = 1; use(hidden) }
  use(saved, issue, hidden)
}`
	for _, path := range []string{"app.ts", "app.tsx", "app.js"} {
		f, err := Extract(t.Context(), Facts{Path: path, Source: []byte(src)}, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Declarations {
			if d.Name == "saved" || d.Name == "issue" {
				t.Fatalf("%s: binding promoted to declaration %+v", path, d)
			}
		}
		for _, name := range []string{"saved", "issue", "hidden"} {
			pos := strings.LastIndex(src, name)
			got := f.Lexical.Lookup(name, Span{Start: pos, End: pos + len(name)})
			if name == "saved" {
				if len(got) != 1 || got[0].Target != -1 || got[0].Kind != "local" || got[0].NameSite.Start != strings.Index(src, name) {
					t.Fatalf("%s: lost destructured var %+v", path, got)
				}
			} else if len(got) > 0 {
				t.Fatalf("%s: %s escaped its block %+v", path, name, got)
			}
		}
	}
}

// +case=Only runtime object keys read properties. The name receiving
// the value has its own lexical binding, including when the key is renamed.
// +link=component://docs/compiler/analysis.md#解构与剩余绑定
func TestObjectBindingReads(t *testing.T) {
	const src = `type Handler = ({ signature }: Row) => void
declare function ambient({ declared }: Row): void
function run({ title: local, ...rest }: Row, [first]: Row[]) {
  for (const { owner } of rest.items) use(owner)
  for (const { length } in rest) use(length)
  return local
}`
	f, err := Extract(t.Context(), Facts{Path: "app.ts", Source: []byte(src)}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"title": "{ title: local, ...rest }", "owner": "{ owner }", "items": "rest"}
	for _, r := range f.References {
		if !r.Member {
			continue
		}
		receiver := f.MemberReceivers[r.Span]
		if pattern, ok := want[r.Name]; !ok || src[receiver.Start:receiver.End] != pattern || src[r.Start:r.End] != r.Name {
			t.Fatalf("unexpected key or receiver %v at %v", r, receiver)
		}
		delete(want, r.Name)
	}
	if len(want) != 0 {
		t.Fatalf("missing reads %v", want)
	}
	start := strings.LastIndex(src, "local")
	if bound := f.Lexical.Lookup("local", Span{Start: start, End: start + len("local")}); len(bound) != 1 || bound[0].NameSite.Start != strings.Index(src, "local") {
		t.Fatalf("renamed binding %v", bound)
	}
}

// +case=The complete applied base is evidence while its final token names the target.
func TestTSCallDeclarationRanges(t *testing.T) {
	const src = "/* λ */ export abstract class Child extends api.Base<number> { ['save']() {} row?: R = init(); } export const a = 1, b = 2;"
	f, err := Extract(t.Context(), Facts{Path: "child.ts", Source: []byte(src)}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	text := func(s ir.Span) string { return src[s.Start:s.End] }
	if len(f.Declarations) != 5 || len(f.TypeRelations) != 1 {
		t.Fatal(f.Declarations, f.TypeRelations)
	}
	child, method, base := f.Declarations[0], f.Declarations[1], f.TypeRelations[0]
	if text(child.SignatureSpan) != "export abstract class Child extends api.Base<number>" || !strings.HasPrefix(text(child.Span), "abstract class Child") {
		t.Fatalf("class %q, signature %q", text(child.Span), text(child.SignatureSpan))
	}
	if method.Name != "save" || text(method.NameSpan) != "['save']" || method.Parent != 0 {
		t.Fatal(method)
	}
	field, first, second := f.Declarations[2], f.Declarations[3], f.Declarations[4]
	if text(field.Span) != "row?: R = init()" || text(field.SignatureSpan) != "row?: R" || text(first.SignatureSpan) != "export const a" || text(second.SignatureSpan) != "b" {
		t.Fatal(field, first, second)
	}
	if text(base.Operand) != "Base" || text(base.Span) != "api.Base<number>" || base.Owner != 0 {
		t.Fatal(base)
	}
}

// +case=A type-only namespace has no value meaning. Class expression names
// are private, while parameter properties share a token with a lexical parameter.
func TestTSCallDeclarationMeanings(t *testing.T) {
	const src = `namespace Types { export interface Row {} }
const Store = class Inner {
  constructor(readonly row: Types.Row, arg: number) { use(row, arg, Inner) }
}
const Crate = class { static self() { return Crate } }
use(Inner, Types)`
	f, err := Extract(t.Context(), Facts{Path: "app.ts", Source: []byte(src)}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	lookup := func(name string, pos int, space ir.BindingSpace) []ir.Binding {
		return f.Lexical.LookupIn(name, Span{Start: pos, End: pos + len(name)}, space)
	}
	outside := strings.LastIndex(src, "Inner")
	if len(lookup("Inner", outside, ir.ValueSpace)) != 0 || len(lookup("Inner", strings.Index(src, "Inner)"), ir.ValueSpace)) != 1 {
		t.Fatal("class expression name escaped its scope or lost its self binding")
	}
	crate := lookup("Crate", strings.LastIndex(src, "Crate"), ir.ValueSpace)
	if len(crate) != 1 || crate[0].Target < 0 || f.Declarations[crate[0].Target].Kind != "variable" {
		t.Fatalf("anonymous class shadowed its variable: %v", crate)
	}
	types := strings.LastIndex(src, "Types")
	if len(lookup("Types", types, ir.ValueSpace)) != 0 || len(lookup("Types", types, ir.NamespaceSpace)) != 1 {
		t.Fatal("type-only namespace acquired a runtime binding")
	}
	row := lookup("row", strings.Index(src, "row, arg"), ir.ValueSpace)
	if len(row) != 1 || row[0].Kind != "parameter" || row[0].Target != -1 {
		t.Fatal(row)
	}
	fields := 0
	for _, d := range f.Declarations {
		if d.Kind == "field" {
			fields++
			if d.NameSpan != row[0].NameSite || d.Parent < 0 || f.Declarations[d.Parent].Name != "Inner" {
				t.Fatalf("unexpected field %+v", d)
			}
		}
	}
	if fields != 1 {
		t.Fatal(f.Declarations)
	}
}

// +case=Only a contiguous group with one implementation has a dispatch
// anchor. Static and instance overloads have independent SDK symbols.
// +link=component://docs/ir/README.md#声明与符号身份
func TestMethodOverloadGroups(t *testing.T) {
	const src = `class Store {
  add(x: string): void
  add(x: number): void
  add(x: string | number) {}
  static add(x: string): void
  static add(x: string) {}
}
class Duplicate { run(): void; run() {} run() {} }
class Split { run(): void; other() {} run() {} }
class Mixed { private run(): void; run() {} }
declare class Ambient { run(): void; run(x: number): void }
interface Contract { run(): void; run(x: number): void }`
	f, err := Extract(t.Context(), Facts{Path: "store.ts", Source: []byte(src)}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	groups := f.DeclarationGroups
	if len(groups) != 2 || !slices.Equal(groups[0], []int{3, 1, 2}) || !slices.Equal(groups[1], []int{5, 4}) {
		t.Fatalf("unexpected method groups: %v", groups)
	}
}

// +case=An overload set has one function value, even with multiple
// exported signatures. Invalid and ambient groups have no implementation.
// +link=component://docs/frontend/typescript.md#函数与方法重载
func TestFunctionOverloadGroups(t *testing.T) {
	const src = `export function pick(x: string): string;
export function pick(x: number): string;
export function pick(x: string | number) { return String(x) }
function split(): void;
const other = true;
function split() {}
function duplicate(): void;
function duplicate() {}
function duplicate() {}
declare function ambient(): void;
declare function ambient(x: number): void;`
	f, err := Extract(t.Context(), Facts{Path: "pick.ts", Source: []byte(src)}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.DeclarationGroups) != 1 || !slices.Equal(f.DeclarationGroups[0], []int{2, 0, 1}) {
		t.Fatalf("unexpected function groups: %v", f.DeclarationGroups)
	}
}

// +case=Only a direct read of the awaited namespace creates an inline item.
// +link=component://docs/frontend/javascript.md#模块绑定
func TestAwaitedImportSelectors(t *testing.T) {
	const src = `async function load(key: string) {
  (await import("./lib")).run();
  (await import("./lib")).run = replacement;
  delete (await import("./lib")).run;
  (await import("./lib"))[key]();
  import("./lib").run();
  (await import(key)).run();
}`
	f, err := Extract(t.Context(), Facts{Path: "use.ts", Source: []byte(src)}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Imports) != 6 || len(f.Imports[0].Bindings) != 1 {
		t.Fatalf("unexpected imports: %+v", f.Imports)
	}
	at := f.Imports[0].Bindings[0].NameSpan
	if item, ok := f.Lexical.InlineImport(at); !ok || item.Import != 0 || item.Binding != 0 || at.Start != strings.Index(src, "run()") {
		t.Fatalf("unexpected inline import at %+v: %+v", at, item)
	}
	for _, imp := range f.Imports[1:] {
		if len(imp.Bindings) != 0 {
			t.Errorf("unexpected member binding: %+v", imp)
		}
	}
}

// +case=AST meta-properties and jump labels cannot capture identically named locals.
// +link=component://docs/frontend/typescript.md#sdk-与语法节点
func TestSyntaxNames(t *testing.T) {
	const src = `export function read(meta, target, outer) {
  outer: while (outer) { if (target) break outer; continue outer }
  return [import.meta, new.target, meta]
}`
	for _, path := range []string{"app.ts", "app.tsx", "app.js"} {
		f, err := Extract(t.Context(), Facts{Path: path, Source: []byte(src)}, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		var got []int
		for _, r := range f.References {
			got = append(got, r.Start)
		}
		want := []int{strings.Index(src, "outer) { if"), strings.Index(src, "target) break"), strings.LastIndex(src, "meta")}
		if !slices.Equal(got, want) {
			t.Errorf("%s: refs %v, want %v", path, got, want)
		}
	}
}
