package pipeline

import (
	"bytes"
	"encoding/gob"
	"errors"
	"maps"
	"testing"
	"time"

	"github.com/compforge/codegraph/internal/frontend"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=The callee of an object copy, a setter and a returned callback
// depends on different operands. Changing a restored input must affect
// only the corresponding call, even after removing all source bytes.
// +link=component://docs/compiler/pipeline.md#调用解析的证据
func TestModuleCallCheckpoint(t *testing.T) {
	ctx := t.Context()
	files := map[string]ir.Facts{}
	for path, src := range map[string]string{
		"impl.ts": `export function first(){}; export function last(){}
  export function make(fn:()=>void){return fn}
  export function set(o:{run:()=>void},fn:()=>void){o.run=fn}`,
		"use.js": `import {first,last,set,make} from './impl'
  export function start(){
   const o={run:first}; o.run=last; const copy={...o}; o.run=first; copy.run()
   const box={run:first}; set(box,last); box.run()
   const f=make(first); f()
  }`,
		"a.py":   "def first(): pass\nclass Base:\n    def run(self): pass\nclass Child(Base): pass\n",
		"b.py":   "def last(): pass\n",
		"use.py": "from a import Child\ndef choose():\n    c = Child()\n    c.run()\n    from a import first as f\n    saved = f\n    from b import last as f\n    saved()\n    f()\n",
	} {
		f, err := frontend.Extract(ctx, path, []byte(src), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		files[path] = f
	}
	cfg := Config{Limits: ir.Limits{Entities: 1000, Relations: 1000, Evidence: 1000, TypeSteps: 10000, FlowSteps: 10000}}
	input, _ := frontend.Prepare(ir.NewAnalysisScope(files), Plan(analysis.O2))
	g, err := cfg.Begin(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if len(input.Scope.Resolution.External) == 0 || g.Scope.Resolution.External != nil || g.Index.Resolution.External != nil {
		t.Fatal("call resolution retained an adapter environment or changed the input scope")
	}
	if g.Preparation.GuardFlows != nil || g.Preparation.Conditions != nil || g.Preparation.Narrowed != nil || g.Preparation.MemberUses != nil || len(g.Resolution.FunctionSummaries["impl.ts"]) == 0 {
		t.Fatal("expected only prepared function summaries after language analysis")
	}
	var data bytes.Buffer
	if err := g.EncodeCheckpoint(ctx, gob.NewEncoder(&data)); err != nil {
		t.Fatal(err)
	}
	restore := func(limits ir.Limits) *ir.Graph {
		t.Helper()
		r, err := ir.DecodeCheckpoint(ctx, gob.NewDecoder(bytes.NewReader(data.Bytes())), input.Plan, limits)
		if err != nil {
			t.Fatal(err)
		}
		if r.Preparation.GuardFlows != nil || len(r.Resolution.FunctionSummaries["impl.ts"]) == 0 {
			t.Fatal("restored CFG or missing function summaries")
		}
		if r.Scope.Resolution.External != nil || r.Index.Resolution.External != nil {
			t.Fatal("restored an adapter environment")
		}
		for path, f := range r.Scope.Files {
			if f.Lexical != nil || f.Values != nil && f.Values.Syntax != nil {
				t.Fatalf("%s: retained adapter state", path)
			}
			for _, s := range r.Calls[path] {
				if len(s.Targets) > 0 || s.Unbound != ir.UncheckedCallee {
					t.Fatalf("%s: resolved at checkpoint: %+v", path, s)
				}
			}
			f.Source = nil
			r.Scope.Files[path] = f
			r.Index.Files[path] = f
		}
		if len(r.Resolution.ParameterInputs) != 0 {
			t.Fatal("premature arguments")
		}
		return r
	}
	finish := func(r *ir.Graph) map[string]string {
		t.Helper()
		if err := Finish(ctx, r, cfg.Limits); err != nil {
			t.Fatal(err)
		}
		checkResolutionReleased(t, r)
		got := map[string]string{}
		for _, path := range []string{"use.js", "use.py"} {
			for _, use := range callUses(r, path) {
				_, _, span := use.Syntax(r.Scope.Files[path])
				key := path + ":" + string(files[path].Source[span.Start:span.End])
				for _, proof := range use.Bindings {
					got[key] += r.Index.Nodes[proof.Target].Name
				}
			}
		}
		return got
	}
	want := map[string]string{
		"use.js:copy.run()":    "last",
		"use.js:set(box,last)": "set",
		"use.js:box.run()":     "last",
		"use.js:make(first)":   "make",
		"use.js:f()":           "first",
		"use.py:saved()":       "first",
		"use.py:f()":           "last",
		"use.py:Child()":       "Child",
		"use.py:c.run()":       "run",
	}
	if got := finish(g); !maps.Equal(got, want) {
		t.Fatalf("direct: %v", got)
	}
	restored := restore(cfg.Limits)
	if got := finish(restored); !maps.Equal(got, want) || restored.FlowSteps != g.FlowSteps || restored.ProofCount() != g.ProofCount() {
		t.Fatalf("restored: %v, flow %d/%d, proofs %d/%d", got, restored.FlowSteps, g.FlowSteps, restored.ProofCount(), g.ProofCount())
	}
	changed := restore(cfg.Limits)
	clear(changed.Resolution.Inputs.Modules.Objects["impl.ts"].Setters)
	clear(changed.Resolution.FunctionSummaries["impl.ts"])
	clear(changed.Resolution.Inputs.Modules.Names)
	delete(want, "use.py:Child()")
	delete(want, "use.js:box.run()")
	delete(want, "use.js:f()")
	if got := finish(changed); !maps.Equal(got, want) {
		t.Fatalf("without receiver, setter and return operands: %v", got)
	}
	short := cfg.Limits
	short.FlowSteps = g.FlowSteps - 1
	var limit *ir.LimitError
	limited := restore(short)
	if err := Finish(ctx, limited, short); !errors.As(err, &limit) || limit.Resource != "FlowSteps" {
		t.Fatalf("expected call resolution flow limit, got %v", err)
	}
	checkResolutionReleased(t, limited)
}
