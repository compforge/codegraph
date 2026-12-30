package pipeline

import (
	"errors"
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=A TSX call supplies the second parameter of a TS function.
// Its entry definition and input are available before dispatch.
// +link=component://docs/compiler/analysis.md#跨函数值流
func TestParameterInputs(t *testing.T) {
	const api = "export function run(n:number,fn:()=>void){fn()}"
	const app = "import {run} from './api'; function save(){}; export function main(){run(1,save)}"
	c := startProgram(t, map[string]string{"api.ts": api, "app.tsx": app})
	at := func(path, source, text string) ir.SourceLocation {
		pos := strings.LastIndex(source, text)
		return ir.SourceLocation{Path: path, Span: ir.Span{Start: pos, End: pos + len(text)}}
	}
	entry := at("api.ts", api[:strings.Index(api, "{")], "fn")
	actual := at("app.tsx", app, "save")
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatal(step.name, err)
		}
		switch step.name {
		case "calls":
			if !c.Resolution.Arguments.Empty() || c.Calls["api.ts"][0].TargetGap() != ir.MissingTarget {
				t.Fatal("premature dispatch")
			}
		case "arguments":
			inputs := c.Resolution.Arguments.Lookup(entry)
			if inputs.Len() != 1 || inputs.At(0).Slot != 1 || inputs.At(0).Callee.Path != "api.ts" || inputs.At(0).Operand(c.Graph) != actual || len(c.Calls["api.ts"][0].Targets) != 0 {
				t.Fatalf("inputs: %+v", inputs)
			}
		case "dispatch":
			site := c.Calls["api.ts"][0]
			if site.TargetGap() != "" || len(site.Targets) != 1 || site.Targets[0].Location == nil || *site.Targets[0].Location != actual || c.Index.Nodes[site.Targets[0].Target].Name != "save" {
				t.Fatalf("site: %+v", site)
			}
			return
		}
	}
	t.Fatal("missing dispatch")
}

// +case=The same entry parameter has two callers. A result consumes
// only its own call, and a returned member can also identify the read.
// +link=component://docs/compiler/analysis.md#返回值来源
func TestReturnedCallableStages(t *testing.T) {
	const factory = "export function wrap(fn:()=>void):()=>void{return fn};export function job():Missing{return {run:()=>42}}"
	const use = "import {wrap,job} from './factory'; function load(){};function save(){};export function run(){const f=wrap(load);wrap(save);f();job().run()}"
	c := startProgram(t, map[string]string{"factory.ts": factory, "use.tsx": use})
	loc := func(path, src, text string) ir.SourceLocation {
		i := strings.Index(src, text)
		return ir.SourceLocation{Path: path, Span: ir.Span{Start: i, End: i + len(text)}}
	}
	name := loc("factory.ts", factory, "wrap")
	call := loc("use.tsx", use, "wrap(load)")
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatal(step.name, err)
		}
		switch step.name {
		case "reaching definitions":
			summary := c.Index.Nodes[declarationAt(t, c.Graph, name.Path, name.Span)].Summary
			if summary.Coverage() != ir.CompleteReturns || !summary.DeclaredResult || len(summary.Returns) != 1 {
				t.Fatalf("summary: %+v", summary)
			}
		case "calls":
			var bound bool
			for site, syntax := range c.CandidateCalls(c.Scope.Files[call.Path]) {
				if syntax.Span != call.Span {
					continue
				}
				if len(site.Targets) != 1 || site.Targets[0].Target.Path != name.Path || c.Index.Nodes[site.Targets[0].Target].Name != "wrap" {
					t.Fatalf("link: %+v", site.Targets)
				}
				bound = true
			}
			if !bound {
				t.Fatal("missing wrap(load)")
			}
		case "dispatch":
			found := 0
			for site, syntax := range c.CandidateCalls(c.Scope.Files[call.Path]) {
				if syntax.Name != "f" && syntax.Name != "run" {
					continue
				}
				found++
				if site.TargetGap() != "" || len(site.Targets) != 1 || site.Targets[0].Basis != "callable_result" || site.Callee == nil || len(site.Callee.Targets) != 1 {
					t.Fatalf("call: %+v", site)
				}
				proof := site.Targets[0]
				if syntax.Name == "f" {
					if c.Index.Nodes[proof.Target].Name != "load" || proof.Location == nil || *proof.Location != call || site.Callee.Targets[0].Ref == proof.Target {
						t.Fatalf("copy: %+v", site)
					}
				} else if site.Callee.Targets[0].Ref != proof.Target || site.Callee.State == ir.Unresolved {
					t.Fatalf("member: %+v", site)
				}
			}
			if found != 2 {
				t.Fatal(found)
			}
			return
		}
	}
	t.Fatal("missing dispatch")
}

// +case=Grouped Go parameters keep their original slots. A captured alias
// reaches the parameter, while the evidence belongs to the caller's copy.
// +link=component://docs/compiler/analysis.md#跨函数值流
func TestGoParameterInputs(t *testing.T) {
	const api = "package p; func run(first, second func()){copy:=second; defer func(){copy()}()}"
	const app = "package p; func load(){};func save(){};func main(){alias:=save;run(load,alias)}"
	c := startProgram(t, map[string]string{"api.go": api, "app.go": app})
	i := strings.Index(api, "second")
	entry := ir.SourceLocation{Path: "api.go", Span: ir.Span{Start: i, End: i + len("second")}}
	j := strings.LastIndex(app, "alias")
	actual := ir.SourceLocation{Path: "app.go", Span: ir.Span{Start: j, End: j + len("alias")}}
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatal(step.name, err)
		}
		switch step.name {
		case "arguments":
			inputs := c.Resolution.Arguments.Lookup(entry)
			if inputs.Len() != 1 || inputs.At(0).Slot != 1 || inputs.At(0).Operand(c.Graph) != actual {
				t.Fatalf("inputs: %+v", inputs)
			}
		case "callback dispatch":
			for site, syntax := range c.CandidateCalls(c.Scope.Files["api.go"]) {
				if syntax.Name != "copy" {
					continue
				}
				if site.TargetGap() != "" || len(site.Targets) != 1 || site.Targets[0].Location == nil || *site.Targets[0].Location != actual || c.Index.Nodes[site.Targets[0].Target].Name != "save" {
					t.Fatalf("site: %+v", site)
				}
				return
			}
		}
	}
	t.Fatal("missing callback")
}

// +case=Dispatch consumes a keyed literal from its own argument site.
// The callee token continues to resolve to the field after dispatch.
// +link=component://docs/compiler/analysis.md#跨函数值流
func TestGoFieldInputs(t *testing.T) {
	const src = "package p;type Job struct{Run func()};func load(){};func use(j Job){j.Run()};func main(){use(Job{Run:load})}"
	c := startProgram(t, map[string]string{"app.go": src})
	f := c.Scope.Files["app.go"]
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatal(step.name, err)
		}
		if step.name != "arguments" && step.name != "callback dispatch" {
			continue
		}
		for site, call := range c.CandidateCalls(f) {
			if call.Name != "Run" {
				continue
			}
			expr := f.Values.Values[call.Span]
			entry := f.Values.Values[expr.Input].Input
			inputs := c.Resolution.Arguments.Lookup(ir.SourceLocation{Path: f.Path, Span: entry})
			if expr.Op != ir.MethodResult || inputs.Len() != 1 || site.Callee == nil || len(site.Callee.Targets) != 1 || c.Index.Nodes[site.Callee.Targets[0].Ref].Name != "Run" {
				t.Fatalf("expr %+v inputs %+v callee %+v", expr, inputs, site.Callee)
			}
			at := inputs.At(0).Operand(c.Graph)
			field := f.Values.Literals[at.Span].Fields["Run"]
			if f.Values.Values[at.Span].Op != ir.ObjectValue || src[field.Value.Start:field.Value.End] != "load" {
				t.Fatal(at, field)
			}
			if step.name == "arguments" {
				if len(site.Targets) != 0 || site.TargetGap() != ir.MissingTarget {
					t.Fatalf("premature dispatch %+v", site)
				}
				continue
			}
			if site.TargetGap() != "" || len(site.Targets) != 1 || c.Index.Nodes[site.Targets[0].Target].Name != "load" || site.Targets[0].Location == nil || *site.Targets[0].Location != at {
				t.Fatalf("targets %+v want %+v", site.Targets, at)
			}
			return
		}
	}
	t.Fatal("missing field dispatch")
}

// +case=A cached parameter supplies two injections at each invocation.
// With one proof left, the second invocation must remain untouched.
// +link=component://docs/compiler/analysis.md#跨函数值流
func TestGoCallbackEvidenceBudget(t *testing.T) {
	const src = "package p;func Work(){};func Run(cb func()){cb();cb()};func Main(){Run(Work);Run(Work)}"
	injections := []int{strings.Index(src, "Run(Work)") + len("Run("), strings.LastIndex(src, "Work")}
	for _, available := range []int{3, 4} {
		dispatched := false
		c := startProgram(t, map[string]string{"main.go": src})
		for _, step := range c.passes() {
			if step.name != "callback dispatch" {
				if err := step.run(t.Context()); err != nil {
					t.Fatal(step.name, err)
				}
				continue
			}
			dispatched = true
			before := c.ProofCount()
			c.limits.Evidence = c.Index.EvidenceCount + before + available
			err := step.run(t.Context())
			var limit *ir.LimitError
			if available == 3 {
				if !errors.As(err, &limit) || limit.Resource != "Evidence" {
					t.Fatal(err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			calls := 0
			for site, call := range c.CandidateCalls(c.Scope.Files["main.go"]) {
				if call.Name != "cb" {
					continue
				}
				calls++
				if calls*2 > available {
					if site.TargetGap() != ir.MissingTarget || len(site.Targets) != 0 {
						t.Fatalf("partial call: %+v", site)
					}
					continue
				}
				if site.TargetGap() != "" || len(site.Targets) != 2 {
					t.Fatalf("incomplete call: %+v", site)
				}
				for i, proof := range site.Targets {
					if proof.Location == nil || proof.Location.Start != injections[i] || proof.Basis != "callable_argument" {
						t.Fatalf("proof %d: %+v", i, proof)
					}
				}
			}
			if calls != 2 || c.ProofCount()-before != available/2*2 {
				t.Fatalf("calls=%d, proofs=%d", calls, c.ProofCount()-before)
			}
			break
		}
		if !dispatched {
			t.Fatal("missing callback dispatch")
		}
	}
}
