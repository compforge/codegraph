package ecmascript

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/compforge/codegraph/internal/compiler/analysis/flow"
	"github.com/compforge/codegraph/internal/ir"
)

// +case=A later receiver lookup can recover the last syntactic return
// after early flow collection. Reachable exits alone are not equivalent.
// +link=component://docs/collector.md
func TestTSFlowCollectedReceiverOperands(t *testing.T) {
	const src = "export function make(flag:boolean){if(flag)return first();return last()} export function skip(flag:boolean){if(flag)return first()}"
	f, err := Extract(t.Context(), Facts{Path: "provider.ts", Language: "typescript", Source: []byte(src)}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	g := ir.NewGraph(ir.NewAnalysisScope(map[string]ir.Facts{f.Path: f}), ir.Limits{})
	if err := ensureReaching(t.Context(), g, []string{f.Path}, 100); err != nil {
		t.Fatal(err)
	}
	owner := g.Scope.Files[f.Path]
	if owner.StructuredFlow != nil || len(f.StructuredFlow) != 3 || owner.Values.Syntax.(*valueSyntax).bodyCount != 3 {
		t.Fatal("collection changed the source or the logical body count")
	}
	sites := make(receiverOperands).forFile(owner)
	if len(sites.returns) != 1 {
		t.Fatalf("unexpected terminal returns: %v", sites.returns)
	}
	for name, result := range sites.returns {
		if src[name.Start:name.End] != "make" || src[result.Start:result.End] != "last()" {
			t.Fatalf("unexpected return operand: %v", sites.returns)
		}
	}
}

// +case=Inline callback results use the actual exits even without an
// independently published declaration for the argument.
func TestTSFlowCallbackExits(t *testing.T) {
	const src = "items.map(x=>{try{return first()}finally{return second()}})[0].save()"
	f, err := Extract(t.Context(), Facts{Path: "input.ts", Language: "typescript", Source: []byte(src)}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	g := ir.NewGraph(ir.AnalysisScope{Files: map[string]ir.Facts{f.Path: f}}, ir.Limits{})
	if err := ensureReaching(t.Context(), g, []string{f.Path}, 100); err != nil {
		t.Fatal(err)
	}
	callbacks := f.Values.Syntax.(*valueSyntax).callbackBodies
	if len(callbacks) != 1 {
		t.Fatal(callbacks)
	}
	for name, owner := range callbacks {
		if owner != -1 {
			t.Fatalf("inline callback has owner %d", owner)
		}
		exits := g.Preparation.InlineSummaries[ir.SourceLocation{Path: f.Path, Span: name}]
		if exits.Coverage() != ir.CompleteReturns || len(exits.Returns) != 1 || src[exits.Returns[0].Start:exits.Returns[0].End] != "second()" {
			t.Fatal(exits)
		}
	}
	g.FinishPreparation()
	if g.Preparation.InlineSummaries != nil {
		t.Fatal("retained inline callback summaries")
	}
}

// +case=An omitted binding has no name. A later field bound from a
// constructor still needs a receiver proof, unlike a bare parameter.
func TestTSFlowConstructorHints(t *testing.T) {
	const src = "function run(C:any,p){const [,...tail]=items; const {part}=new C(); part.save(); p.save()}"
	f, err := Extract(t.Context(), Facts{Path: "input.ts", Language: "typescript", Source: []byte(src)}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"part": "receiver_binding", "p": "method_name"}
	for _, call := range f.Calls {
		if call.Name != "save" {
			continue
		}
		if len(call.Targets) != 1 || call.Targets[0].Kind != "method" || call.Targets[0].Basis != want[call.Receiver] {
			t.Fatalf("unexpected target %+v", call)
		}
		delete(want, call.Receiver)
	}
	if len(want) != 0 {
		t.Fatal(want)
	}
}

// +case=The for-update reaches the next read after continue through finally.
// A break from the switch alone cannot skip the following loop break.
func TestTSFlowUpdate(t *testing.T) {
	const src = "let f=a; for(;flag;f=b){ f(); switch(k){case 1: try{continue}finally{} default:break} break }"
	const path = "test.ts"
	f, err := Extract(t.Context(), Facts{Path: path, Language: "typescript", Source: []byte(src)}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	g := ir.NewGraph(ir.AnalysisScope{Files: map[string]ir.Facts{path: f}}, ir.Limits{})
	paths := []string{path}
	if err := flow.FindReachingDefinitions(t.Context(), g, paths, 100); err != nil {
		t.Fatal(err)
	}
	start := strings.Index(src, "f()")
	sites := g.ValueSources(ir.SourceLocation{Path: path, Span: Span{Start: start, End: start + 1}})
	if len(sites) != 2 || src[sites[0].Start:sites[0].End] != "a" || src[sites[1].Start:sites[1].End] != "b" {
		t.Fatalf("loop operands %v", sites)
	}
}

// +case=Setter indexing can fail after write analysis succeeds. Retrying
// the request must report the exhausted budget again, never a cache hit.
// +link=component://docs/resource.md#计算与释放契约
func TestReceiverAnalysisLifetime(t *testing.T) {
	syntax := &valueSyntax{calls: []Span{{End: 1}, {Start: 2, End: 3}}}
	v := &ir.ValueFlow{Syntax: syntax}
	scope := ir.NewAnalysisScope(map[string]ir.Facts{"a.ts": {Values: v}})
	flowFor := func(budget int) *receiverAnalysis {
		return &receiverAnalysis{graph: ir.NewGraph(scope, ir.Limits{FlowSteps: budget}), path: "a.ts", syntax: syntax, values: v}
	}
	p := flowFor(1)
	for range 2 {
		var limit *ir.LimitError
		if err := p.Analyze(t.Context()); !errors.As(err, &limit) || p.writes != nil || p.setters != nil || p.uncertain != nil {
			t.Fatal("incomplete setter analysis", err)
		}
	}
	p = flowFor(0)
	for range 2 {
		before := p.graph.FlowSteps
		first, end := context.WithCancel(t.Context())
		err := p.Analyze(first)
		end()
		if err != nil || p.writes == nil || p.setters == nil {
			t.Fatal("missing analysis", err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := p.Analyze(ctx); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if err := p.Analyze(t.Context()); err != nil || p.graph.FlowSteps-before != len(syntax.calls) {
			t.Fatal("unexpected work", err, p.graph.FlowSteps)
		}
		run := receiverFlow{receiverAnalysis: p, ctx: t.Context()}
		if _, err := run.reader().CopiedField("a.ts", Span{End: 1}, "x", Span{End: 2}); err != nil {
			t.Fatal("cached writes retained the first context", err)
		}
		p.Release()
		p.Release()
		if p.writes != nil || p.setters != nil || p.uncertain != nil {
			t.Fatal("retained receiver data")
		}
	}
}

// +case=An untracked reassignment clears a known root. A read without a
// known root can still identify the member whose value was copied.
func TestSparseObjectOrigins(t *testing.T) {
	const src = "function run(input: object) { const alias = (input); let value = {}; value = unknown; return [alias, value] }"
	f, err := Extract(t.Context(), Facts{Path: "origin.ts", Language: "typescript", Source: []byte(src)}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	for site, o := range f.Values.Origins {
		if o == (ir.ObjectOrigin{}) {
			t.Fatalf("empty origin at %v", site)
		}
	}
	site := func(name string) Span {
		start := strings.Index(src, name)
		return Span{Start: start, End: start + len(name)}
	}
	if f.Values.Origins[site("alias")].Root != site("input") {
		t.Fatal("lost parameter origin")
	}
	if _, ok := f.Values.Origins[site("value")]; ok {
		t.Fatal("stale origin after reassignment")
	}
	read := ir.ObjectOrigin{Read: site("alias")}
	f.Values.Origins[site("alias")] = read
	f.Values.CopyOrigin(site("value"), site("alias"))
	if f.Values.Origins[site("value")] != read {
		t.Fatal("lost member read")
	}
}
