package ecmascript

import (
	"strings"
	"testing"
	"time"

	"github.com/compforge/codegraph/internal/compiler/analysis/flow"
	"github.com/compforge/codegraph/internal/compiler/ir"
)

// +case=Inline callback results use the actual exits even without an
// independently published declaration for the argument.
func TestTSFlowCallbackExits(t *testing.T) {
	const src = "items.map(x=>{try{return first()}finally{return second()}})[0].save()"
	f, err := Extract(t.Context(), Facts{Path: "input.ts", Language: "typescript", Source: []byte(src)}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	g := ir.NewGraph(ir.BuildScope{Files: map[string]ir.Facts{f.Path: f}}, ir.Limits{})
	if err := lowerValueFlow(t.Context(), g, []string{f.Path}, 100); err != nil {
		t.Fatal(err)
	}
	callbacks := f.Values.Syntax.(*valueSyntax).callbackBodies
	if len(callbacks) != 1 {
		t.Fatal(callbacks)
	}
	for _, name := range callbacks {
		exits := g.Flow[f.Path].Functions[name]
		if exits.MayOmitValue || len(exits.Returns) != 1 || src[exits.Returns[0].Start:exits.Returns[0].End] != "second()" {
			t.Fatal(exits)
		}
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
	g := ir.NewGraph(ir.BuildScope{Files: map[string]ir.Facts{path: f}}, ir.Limits{})
	paths := []string{path}
	if err := flow.Lower(t.Context(), g, paths, 100); err != nil {
		t.Fatal(err)
	}
	if err := flow.FindReachingDefinitions(t.Context(), g, paths, 100); err != nil {
		t.Fatal(err)
	}
	start := strings.Index(src, "f()")
	sites := g.ValueSources(ir.SourceLocation{Path: path, Span: Span{Start: start, End: start + 1}})
	if len(sites) != 2 || src[sites[0].Start:sites[0].End] != "a" || src[sites[1].Start:sites[1].End] != "b" {
		t.Fatalf("loop operands %v", sites)
	}
}
