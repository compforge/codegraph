package semantics_test

import (
	"context"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
)

// +case=Type evidence follows imported declarations, with aliases and array elements bound at their defining sites.
func TestTypedMemberBinding(t *testing.T) {
	defs := `export interface Base { id: string }
export interface Leaf extends Base { title: string }
export interface List { items: Leaf[] }
export function get(): List { throw 0 }
`
	source := `import { get, List as Items } from "./lib"
interface Leaf { title: number }
interface Merged { first: number }
interface Merged { second: number }
type Box = { value: Leaf }
export function run(xs: Items, m: Merged, b: Box) {
    const first = xs.items[0]
    first.title = get().items[0].title
    return [first.id, m.second, b.value.title]
}
`
	g, report, err := cg.Build(context.Background(), "binding", []cg.Document{{Path: "app.ts", Content: []byte(source)}, {Path: "lib.ts", Content: []byte(defs)}}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := map[int]string{}
	for _, tc := range []struct {
		expr, path, name string
		kind             cg.RelationKind
		confidence       cg.Confidence
	}{
		{"xs.items", "lib.ts", "List.items", cg.Reads, cg.Exact},
		{"first.title", "lib.ts", "Leaf.title", cg.Writes, cg.Exact},
		{"get().items", "lib.ts", "List.items", cg.Reads, cg.Exact},
		{"get().items[0].title", "lib.ts", "Leaf.title", cg.Reads, cg.Exact},
		{"first.id", "lib.ts", "Base.id", cg.Reads, cg.Scoped},
		{"m.second", "app.ts", "Merged.second", cg.Reads, cg.Exact},
		{"b.value.title", "app.ts", "Leaf.title", cg.Reads, cg.Exact},
		{"b.value", "app.ts", "Box.value", cg.Reads, cg.Exact},
	} {
		at := strings.Index(source, tc.expr) + strings.LastIndex(tc.expr, ".") + 1
		want[at] = tc.expr
		for _, r := range g.Relations() {
			if r.Location.Path != "app.ts" || r.Location.StartByte != at || (r.Kind != cg.Reads && r.Kind != cg.Writes) {
				continue
			}
			target, _ := g.Node(r.Target)
			if want[at] == "" || target.Location.Path != tc.path || target.QualifiedName != tc.name || r.Kind != tc.kind || r.Confidence != tc.confidence || r.Evidence[0].Basis != "typed_member" {
				t.Errorf("%s got %s %s %s %s", tc.expr, target.Location.Path, target.QualifiedName, r.Kind, r.Confidence)
			}
			delete(want, at)
		}
	}
	if len(want) > 0 {
		t.Errorf("missing %v, diagnostics %+v", want, report.Diagnostics)
	}
}

func TestUnknownReceiversDoNotBorrowMembers(t *testing.T) {
	source := `interface Item { title: string }
type Choice = {title: string} | {title: number}
class Holder {static title: string}
function unknown(x:any) {return x.title}
function shadow<Item>(x:Item) {return x.title}
function choice(x:Choice) {return x.title}
function instance(x:Holder) {return x.title}
function absent(x:Item) {return x.missing}
function cycle() {const x=y, y=x;return x.title}
`
	g, report, err := cg.Build(context.Background(), "binding", []cg.Document{{Path: "app.ts", Content: []byte(source)}}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	reasons := map[int]string{}
	for _, d := range report.Diagnostics {
		if d.Code == "unresolved_reference" && (d.Message == "title" || d.Message == "missing") {
			reasons[d.Location.Line] = d.Reason
		}
	}
	for _, r := range g.Relations() {
		if r.Kind == cg.Reads || r.Kind == cg.Writes || r.Kind == cg.BindsTo {
			if n, _ := g.Node(r.Target); n.Name == "title" {
				t.Errorf("unproven member %+v", r)
			}
		}
	}
	for line := 4; line <= 9; line++ {
		reason := "receiver_type_unknown"
		if line == 7 || line == 8 {
			reason = "member_not_bound"
		}
		if reasons[line] != reason {
			t.Errorf("line %d: %v", line, reasons)
		}
	}
}

func TestTypeParameterPreservesValueNamespace(t *testing.T) {
	code := `function Item(){} function run<Item>(x:Item){Item()}`
	g, _, err := cg.Build(context.Background(), "generic", []cg.Document{{Path: "a.ts", Content: []byte(code)}}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	called := false
	for _, r := range g.Relations() {
		if r.Kind == cg.Calls && r.Confidence == cg.Exact {
			called = true
		}
		if r.Kind == cg.UsesType {
			t.Fatal("type parameter bound to function", r)
		}
	}
	if !called {
		t.Fatal("missing value binding")
	}
}

func TestLiteralKeysAndValueUses(t *testing.T) {
	for _, ext := range []string{"js", "ts", "tsx"} {
		source := `const color = "red"
export function value(){return {color: 1, [color]: 2, color}}`
		g, report, err := cg.Build(context.Background(), "key", []cg.Document{{Path: "a." + ext, Content: []byte(source)}}, cg.Options{})
		if err != nil {
			t.Fatal(err)
		}
		sites := map[int]bool{}
		for _, r := range g.Relations() {
			if r.Kind == cg.Reads {
				sites[r.Location.StartByte] = true
			}
		}
		if len(sites) != 2 || !sites[strings.Index(source, "[color")+1] || !sites[strings.LastIndex(source, "color")] {
			t.Error(ext, sites)
		}
		for _, d := range report.Diagnostics {
			if d.Message == "color" {
				t.Error(d)
			}
		}
	}
}

func TestPythonRedirectedStorage(t *testing.T) {
	source := `total = 0
def outer():
    total = 1
    def add():
        global total
        total = total + 1
    def bump():
        nonlocal item
        item = item + 1
    item = 2
    return add, bump
`
	g, _, err := cg.Build(context.Background(), "scope", []cg.Document{{Path: "scope.py", Content: []byte(source)}}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	count := map[int]map[cg.RelationKind]int{6: {}, 9: {}}
	for _, r := range g.Relations() {
		line := r.Location.Line
		if count[line] == nil || (r.Kind != cg.Reads && r.Kind != cg.Writes && r.Kind != cg.Captures) {
			continue
		}
		n, _ := g.Node(r.Target)
		if line == 6 && n.QualifiedName != "total" || line == 9 && n.QualifiedName != "outer.item" {
			t.Fatal(line, n.QualifiedName)
		}
		count[line][r.Kind]++
	}
	for line, m := range count {
		if m[cg.Reads] != 1 || m[cg.Writes] != 1 || line == 6 && m[cg.Captures] != 0 || line == 9 && m[cg.Captures] != 2 {
			t.Fatal(count)
		}
	}
}
