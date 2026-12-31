package pipeline

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/compforge/codegraph/internal/frontend"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=Module adapters publish the final call proof once. A missing
// import in Partial Compilation must not leave a callable candidate.
// +link=component://docs/compiler/analysis.md#函数值绑定
func TestModuleCallableDispatch(t *testing.T) {
	for _, tc := range []struct{ ext, app, lib string }{
		{"ts", `import {work} from "./lib"; export function run(){ work() }`, `export function work() {}`},
		{"py", "from lib import work\ndef run(): work()\n", "def work(): pass\n"},
	} {
		t.Run(tc.ext, func(t *testing.T) {
			for _, complete := range []bool{true, false} {
				app, lib := "app."+tc.ext, "lib."+tc.ext
				files := map[string]string{app: tc.app}
				if complete {
					files[lib] = tc.lib
				}
				c := startProgram(t, files)
				checked := false
				for _, step := range c.passes() {
					before := c.ProofCount()
					if err := step.run(t.Context()); err != nil {
						t.Fatal(step.name, err)
					}
					if len(c.Resolution.Callables) != 0 {
						t.Fatal("unexpected intermediate callable", step.name)
					}
					if step.name != "calls" {
						continue
					}
					checked = true
					sites := c.Calls[app]
					if len(sites) != 1 {
						t.Fatal(sites)
					}
					got := sites[0]
					if complete {
						if len(got.Targets) != 1 || got.Targets[0].Target != ir.DeclarationRef(lib, 0) || got.Targets[0].Basis != "imported_binding" || c.ProofCount() != before+1 {
							t.Fatalf("call %+v, proof delta %d", got, c.ProofCount()-before)
						}
					} else if len(got.Targets) != 0 || c.ProofCount() != before {
						t.Fatalf("unproven call %+v", got)
					}
				}
				if !checked {
					t.Fatal("missing calls pass")
				}
			}
		})
	}
}

// +case=An extracted method depends on its receiver before calls are
// published. A signature-only parameter supplies a result without a target.
// +link=component://docs/compiler/analysis.md#函数值绑定
func TestCallableValueInference(t *testing.T) {
	const src = `import {Service, Row} from "./model"
export function run(s:Service<Row>, task:()=>Row) {
  const f=s.load
  f().save()
  task().save()
}`
	const model = `export interface Service<T>{load():T}
export class Row{save(){}}`
	c := startProgram(t, map[string]string{"app.ts": src, "model.ts": model})
	site := func(token string) ir.SourceLocation {
		start := strings.LastIndex(src, token)
		return ir.SourceLocation{Path: "app.ts", Span: ir.Span{Start: start, End: start + len(token)}}
	}
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatal(step.name, err)
		}
		switch step.name {
		case "inference":
			if len(c.Calls) != 0 || len(c.Resolution.Callables) != 0 {
				t.Fatal("premature call binding")
			}
			checkSourceMember(t, c, "app.ts", site("load").Start, "model.ts", "Service", "load")
			for _, start := range []int{strings.Index(src, "save"), strings.LastIndex(src, "save")} {
				checkSourceMember(t, c, "app.ts", start, "model.ts", "Row", "save")
			}
		case "calls":
			var copied, signature bool
			for call, expr := range c.CandidateCalls(c.Scope.Files["app.ts"]) {
				switch expr.NameSpan {
				case site("task").Span:
					signature = len(call.Targets) == 0
				case site("f").Span:
					copied = len(call.Targets) == 1 && call.Targets[0].Target.Path == "model.ts" && c.Index.Nodes[call.Targets[0].Target].Name == "load"
				}
			}
			if !copied || !signature {
				t.Fatalf("copied method resolved=%v, signature only=%v", copied, signature)
			}
			return
		}
	}
	t.Fatal("missing calls pass")
}

// +case=One selector keeps the original property for navigation and the
// last assignment for both its result and its eventual call target.
// +link=component://docs/compiler/analysis.md#属性中的函数值
func TestStoredCallableStages(t *testing.T) {
	t.Run("literal", func(t *testing.T) { checkStoredCallableStages(t, "const task={execute:missing}", false) })
	t.Run("method", func(t *testing.T) { checkStoredCallableStages(t, "const task=new Task()", true) })
}

func checkStoredCallableStages(t *testing.T, setup string, method bool) {
	t.Helper()
	const model = `export class Row { save(){} }
export class Task {execute():unknown {throw 0}}
export function load(){return new Row()}`
	src := `import {load,Task} from "./model"
export function run(){
 ` + setup + `
 task.execute=load
 task.execute().save()
}`
	c := startProgram(t, map[string]string{"app.ts": src, "model.ts": model})
	last := func(text string) ir.Span {
		i := strings.LastIndex(src, text)
		return ir.Span{Start: i, End: i + len(text)}
	}
	site := ir.SourceLocation{Path: "app.ts", Span: last("execute")}
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatal(step.name, err)
		}
		switch step.name {
		case "inference":
			s := c.Selections[site]
			if method {
				if len(s.Members) != 1 || s.Members[0].Path != "model.ts" || c.Index.Nodes[s.Members[0].Ref].Name != "execute" {
					t.Fatalf("missing method declaration: %+v", s.Members)
				}
			} else if s.Property == nil || s.Property.Start != strings.Index(src, "execute") {
				t.Fatalf("missing literal property: %+v", s.Property)
			}
			if len(c.Calls) != 0 {
				t.Fatal("calls published before binding")
			}
		case "calls":
			for _, want := range []struct {
				span ir.Span
				name string
			}{{site.Span, "load"}, {last("save"), "save"}} {
				found := false
				for _, call := range c.Calls["app.ts"] {
					if c.Scope.Files["app.ts"].Calls[call.Ordinal].NameSpan != want.span {
						continue
					}
					if len(call.Targets) != 1 || call.Targets[0].Target.Path != "model.ts" || c.Index.Nodes[call.Targets[0].Target].Name != want.name || want.name == "load" && call.Targets[0].Basis != "callable_binding" {
						t.Errorf("expected %s at %v, got %+v", want.name, want.span, call)
					}
					found = true
				}
				if !found {
					t.Errorf("missing %s at %v", want.name, want.span)
				}
			}
			return
		}
	}
	t.Fatal("missing stored function call")
}

// +case=Only a uniquely bound synchronous setter can replace a literal
// property. The final call must identify the argument supplied by the caller.
// +link=component://docs/compiler/analysis.md#成员值流
func TestMemberFlowStages(t *testing.T) {
	const model = `export function change(box, fn){box.run=fn}
export function maybe(box, fn){if(fn)box.run=fn}
export async function later(box, fn){box.run=fn}
export function* deferred(box, fn){box.run=fn}
export function load(){}`
	const src = `import {change,maybe,later,deferred,load} from "./model"
export function use(){
 const task={run:missing}
 const alias=task
 maybe(alias,load)
 later(alias,load)
 deferred(alias,load)
 change(alias,load)
 task.run()
}`
	c := startProgram(t, map[string]string{"app.tsx": src, "model.ts": model})
	last := func(token string) ir.Span {
		i := strings.LastIndex(src, token)
		return ir.Span{Start: i, End: i + len(token)}
	}
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatal(step.name, err)
		}
		if step.name == "calls" {
			for _, call := range c.Calls["app.tsx"] {
				if c.Scope.Files["app.tsx"].Calls[call.Ordinal].NameSpan == last("run") && len(call.Targets) == 1 && c.Index.Nodes[call.Targets[0].Target].Name == "load" {
					return
				}
			}
		}
	}
	t.Fatal("missing call through updated receiver")
}

// +case=A computed callee and the last call inside its body have distinct
// callable bindings before application classification.
// +link=component://docs/compiler/analysis.md#函数值绑定
func TestGoLiteralCallableBinding(t *testing.T) {
	const src = "package p; func work(){}; func run(){ f:=func(){work()}; alias:=f; (func(){alias()})() }"
	c := startProgram(t, map[string]string{"app.go": src})
	span := func(token string) ir.Span {
		i := strings.LastIndex(src, token)
		return ir.Span{Start: i, End: i + len(token)}
	}
	f := c.Scope.Files["app.go"]
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatal(err)
		}
		if step.name != "callables" {
			continue
		}
		if len(c.Calls) != 0 {
			t.Fatal("applications published before classification")
		}
		for use, literal := range map[string]string{"alias": "func(){work()}", "func(){alias()}": "func(){alias()}"} {
			i, ok := f.Values.FunctionLiterals[span(literal)]
			b := c.Resolution.Callables[ir.SourceLocation{Path: f.Path, Span: span(use)}]
			if !ok || len(b.Targets) != 1 || b.Targets[0].Ref != ir.DeclarationRef(f.Path, i) || f.Declarations[i].Span != span(literal) || b.Basis != "callable_binding" {
				t.Fatalf("use %q bound to %+v, want %q", use, b, literal)
			}
		}
		return
	}
	t.Fatal("missing callables pass")
}

// +case=The same predeclared name can denote a builtin, a local function
// or a dynamic parameter. A conversion never contributes a call.
// +link=component://docs/frontend/go.md#引用与类型线索
func TestGoBuiltinCallOrigin(t *testing.T) {
	const src = `package p
func Size(s string) int { return (len)(s) }
func Push(s []int) []int { return append(s, 1) }
func Local() int { len := func(string) int { return 7 }; return len("abc") }
func Param(len func(string) int) int { return len("abc") }
func Convert(n int) int { return int(n) }`
	f, err := frontend.Extract(t.Context(), "app.go", []byte(src), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		t.Run(string(level), func(t *testing.T) {
			plan := Plan(level)
			input, _ := frontend.Prepare(ir.NewSources(ir.NewAnalysisScope(map[string]ir.Facts{f.Path: f})), plan)
			config := Config{Limits: ir.Limits{Entities: 100, Relations: 200, Evidence: 300}}
			g, err := config.compile(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			uses := callUses(g, f.Path)
			calls := map[string]ir.Use{}
			for _, u := range uses {
				calls[f.Declarations[u.Owner].Name] = u
			}
			if len(uses) != 4 || len(calls) != 4 {
				t.Fatalf("calls including conversions: %+v", calls)
			}
			for _, name := range []string{"Size", "Push"} {
				if u := calls[name]; u.Origin != pkg.OriginBuiltin || u.Status != pkg.StatusResolved || len(u.Bindings) != 0 {
					t.Errorf("%s: %+v", name, u)
				}
			}
			local := calls["Local"]
			if local.Origin != pkg.OriginRepository || local.Status != pkg.StatusResolved || len(local.Bindings) != 1 ||
				local.Bindings[0].Basis != "callable_binding" || g.Index.Nodes[local.Bindings[0].Target].Name != "func" {
				t.Fatalf("local: %+v", local)
			}
			param := calls["Param"]
			findings := slices.Collect(g.Findings())
			if param.Origin != pkg.OriginUnknown || param.Status != pkg.StatusDynamic || len(param.Bindings) != 0 ||
				len(findings) != 1 || findings[0].Code != "dynamic_call" || findings[0].Span != f.Calls[param.Ordinal].Span {
				t.Fatalf("parameter: %+v, findings: %+v", param, findings)
			}
		})
	}
}
