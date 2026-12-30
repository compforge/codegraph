package semantics_test

import (
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=An instantiated function has one call site even when its result is assigned or returned.
// +link=component://docs/frontend/go.md#语言能力与限制
func TestGoGenericApplications(t *testing.T) {
	const src = `package app
import m "example.org/model"
func coerceLocal[T any](v T) T { return v }
func Entry(v int) int {
 a := coerce[int](v)
 b := m.Pair[int, string](a)
 coerceLocal[int](b)
 _ = m.List[int](nil)
 return m.Pick[int](coerce[int](v))
}`
	docs := []cg.Document{
		{Path: "app.go", Content: []byte(src)},
		{Path: "other.go", Content: []byte("package app\nfunc coerce[T any](v T) T {return v}")},
		{Path: "model/lib.go", Content: []byte(`package model
type List[T any] []T
func Pair[T,U any](v T) T {return v}
func Pick[T any](v T) T {return v}`)},
	}
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		g, report, err := cg.Analyze(t.Context(), "generic", docs, cg.Options{Level: level, ModulePath: "example.org"})
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]int{"coerce[int](v)": 2, "m.Pair[int, string](a)": 1, "m.Pick[int](coerce[int](v))": 1}
		if level == analysis.O2 {
			want["coerceLocal[int](b)"] = 1
		}
		for _, r := range g.Relations() {
			if r.Kind != cg.Calls || r.Location.Path != "app.go" {
				continue
			}
			expr := src[r.Location.StartByte:r.Location.EndByte]
			target, _ := g.Node(r.Target)
			if target.Location.Path == "app.go" && level == analysis.O1 {
				continue
			}
			if want[expr] == 0 || target.Kind != cg.Function || !strings.HasPrefix(strings.TrimPrefix(expr, "m."), target.Name+"[") {
				t.Fatalf("%s unexpected call %s to %s", level, expr, target.QualifiedName)
			}
			want[expr]--
		}
		for expr, n := range want {
			if n != 0 {
				t.Errorf("%s missed %d x %s: %+v", level, n, expr, report.Gaps())
			}
		}
	}
}

// +case=Await applies to the call result. Neither await nor its comments belong to the callee.
// +link=component://docs/frontend/javascript.md#模块绑定
func TestAwaitedGenericApplications(t *testing.T) {
	const lib = `export class Item { save() {} }
export async function load<T>(x: number): Promise<Item> { return new Item() }`
	const src = `import {load} from "./model"
import * as api from "./model"
async function run(x: number){
 const item = await /* note */ load<string | null>(x)
 item.save()
 return x ? await api.load<number>(x) : await load<string>(x)
}
async function local(load: any){ return await load<number>(1) }`
	for _, ext := range []string{".ts", ".tsx"} {
		for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
			path := "app" + ext
			g, report, err := cg.Analyze(t.Context(), "await", []cg.Document{{Path: path, Content: []byte(src)}, {Path: "model.ts", Content: []byte(lib)}}, cg.Options{Level: level})
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]string{"load<string | null>(x)": "load", "api.load<number>(x)": "load", "load<string>(x)": "load", "item.save()": "Item.save"}
			for _, r := range g.Relations() {
				if r.Kind != cg.Calls || r.Location.Path != path {
					continue
				}
				target, _ := g.Node(r.Target)
				expr := src[r.Location.StartByte:r.Location.EndByte]
				if want[expr] != target.QualifiedName || target.Location.Path != "model.ts" {
					t.Errorf("%s %s unexpected call %s to %s", ext, level, expr, target.QualifiedName)
				}
				delete(want, expr)
			}
			if len(want) > 0 {
				t.Errorf("%s %s missing %v: %+v", ext, level, want, report.Gaps())
			}
		}
	}
}

// +case=An indexed function value cannot inherit the target of a shadowed generic declaration.
func TestGoIndexedCallee(t *testing.T) {
	const source = `package app
func Run[T any](x T) {}
func entry(Run []func(int), index int) {
	Run[index](1)
}
`
	g, _, err := cg.Analyze(t.Context(), "index", []cg.Document{{Path: "app.go", Content: []byte(source)}}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range g.Relations() {
		if r.Kind == cg.Calls {
			t.Fatal(r)
		}
	}
}

// +case=The call span, callee token, type arguments and value arguments remain distinct.
func TestExplicitTypeArguments(t *testing.T) {
	for _, tc := range []struct{ path, src, expr, types string }{
		{"app.go", "package app\nvar x = m.Load[int, []byte](1)", "m.Load[int, []byte](1)", "int;[]byte"},
		{"app.ts", "import {Load} from './lib'; async function f(){return await Load<string | null, /*t*/ number>(1)}", "Load<string | null, /*t*/ number>(1)", "string | null;number"},
		{"app.tsx", "async function f(){return (await Load)<number>(1)}", "(await Load)<number>(1)", "number"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			e, err := cg.NewExtractor(cg.ExtractionOptions{})
			if err != nil {
				t.Fatal(err)
			}
			f, err := e.Extract(t.Context(), cg.Document{Path: tc.path, Content: []byte(tc.src)})
			if err != nil {
				t.Fatal(err)
			}
			if len(f.Calls) != 1 {
				t.Fatal(f.Calls)
			}
			c := f.Calls[0]
			text := func(at cg.Location) string { return tc.src[at.StartByte:at.EndByte] }
			var args []string
			for _, loc := range c.TypeArguments {
				args = append(args, text(loc))
			}
			if c.NameLocation == nil || text(*c.NameLocation) != "Load" || text(c.Location) != tc.expr || strings.Join(args, ";") != tc.types {
				t.Fatalf("call %+v, type arguments %q", c, args)
			}
			if tc.path == "app.ts" {
				if len(f.Invocations) != 1 {
					t.Fatal(f.Invocations)
				}
				v := f.Invocations[0]
				if v.Location != c.Location || v.Target == nil || v.Target.Module != "./lib" || v.Receiver != "" || len(v.Arguments) != 1 || v.Arguments[0].Text != "1" {
					t.Fatal(v)
				}
			}
		})
	}
}
