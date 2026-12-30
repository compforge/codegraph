package pipeline

import (
	"bytes"
	"encoding/gob"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=Two open parameters share a checked method set across 64
// specializations. Stop before expanding all of them, but retain enough
// inputs to fail the real argument pass after direct calls are bound.
// +link=component://docs/compiler/analysis.md#接口实参分派
func TestGoCheckedSlotBudget(t *testing.T) {
	const methods, instances = 24, 64
	var src strings.Builder
	src.WriteString("package p\ntype Port[T any] interface {\n")
	for i := range methods {
		fmt.Fprintf(&src, "M%d()\n", i)
	}
	src.WriteString("}\ntype Worker struct{}\n")
	for i := range methods {
		fmt.Fprintf(&src, "func (Worker) M%d() {}\n", i)
	}
	src.WriteString("func Accept[T any](a,b Port[T], flag bool) {}\nfunc Boot(){\n")
	for i := range instances {
		fmt.Fprintf(&src, "Accept[[%d]int](Worker{},Worker{},true)\n", i)
	}
	src.WriteString("}")
	for _, tc := range []struct {
		name          string
		reject, relax bool
	}{
		{name: "limited"},
		{name: "raised after projection", relax: true},
		{name: "rejected operands", reject: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := src.String()
			if tc.reject {
				source = strings.Replace(source, ",true)", ",42)", instances-1)
			}
			input := prepareProgram(t, map[string]string{"api.go": source})

			c := Config{Limits: ir.Limits{Entities: 1000, Relations: 10000, Evidence: 10000}}.start(input)
			const allowance = 14 * methods
			for _, step := range c.passes() {
				if step.name == "prepare Go calls" {
					c.limits.Evidence = c.Index.EvidenceCount + c.ProofCount() + allowance
				}
				if step.name == "arguments" {
					err := step.run(t.Context())
					var budget *ir.LimitError
					switch {
					case tc.reject:
						if err != nil || len(c.Resolution.InterfaceDispatch.Arguments) != 2 || c.Resolution.InterfaceDispatch.CandidateCount != 2*methods {
							t.Fatalf("remaining valid injection: %v, %+v", err, c.Resolution.InterfaceDispatch)
						}
					case tc.relax:
						if err == nil || errors.As(err, &budget) {
							t.Fatalf("expected inconsistent truncated inputs, got %v", err)
						}
					case !errors.As(err, &budget) || budget.Resource != "Evidence":
						t.Fatalf("expected evidence limit during arguments, got %v", err)
					}
					if err != nil && len(c.Resolution.InterfaceDispatch.Arguments) != 0 {
						t.Fatal("partial interface dispatch")
					}
					return
				}
				if err := step.run(t.Context()); err != nil {
					t.Fatal(step.name, err)
				}
				if step.name != "prepare Go calls" {
					continue
				}
				in := c.Resolution.Inputs.Checked
				if err := in.Validate(t.Context(), c.Graph); err != nil {
					t.Fatal(err)
				}
				slots := 0
				for _, app := range in.Applications {
					slots += len(app.Slots)
				}
				want := (allowance-instances)/methods + 1
				if tc.reject {
					want = 2
				}
				if slots != want || in.Truncated == tc.reject || len(in.MethodSets) != 1 || len(in.MethodSets[0]) != methods {
					t.Fatalf("slots=%d, truncated=%t, sets=%d", slots, in.Truncated, len(in.MethodSets))
				}
				if tc.relax {
					c.limits.Evidence = 10000
				}
			}
			t.Fatal("missing arguments pass")
		})
	}
}

// +case=Removing the package callable after decoding prevents both the
// interface injection and the callback. Removing only the literal type
// leaves the method proof intact while blocking the field callback.
// +link=component://docs/compiler/analysis.md#跨函数值流
func TestGoCheckpointOperands(t *testing.T) {
	input := prepareProgram(t, map[string]string{
		"api.go": "package p; type Sink interface{ Send() }; type Job struct{ Run func() }; func Use(s Sink, j Job){ s.Send(); j.Run() }",
		"app.go": "package p; type Worker struct{}; func(Worker) Send(){}; func Work(){}; func Boot(){ Use(Worker{}, Job{Run:Work}) }",
	})
	ctx := t.Context()
	cfg := Config{Limits: ir.Limits{Entities: 100, Relations: 200, Evidence: 300, TypeSteps: 10000, FlowSteps: 10000}}

	g, err := cfg.Begin(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	checkNoSignatures(t, g)
	var buf bytes.Buffer
	if err := g.EncodeCheckpoint(ctx, gob.NewEncoder(&buf)); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name               string
		methods, callbacks int
	}{
		{"all inputs", 2, 1},
		{"no callable", 1, 0},
		{"no literal type", 2, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			restored, err := ir.DecodeCheckpoint(ctx, gob.NewDecoder(bytes.NewReader(buf.Bytes())), g.Plan, cfg.Limits)
			if err != nil {
				t.Fatal(err)
			}
			checkNoSignatures(t, restored)
			if len(restored.Resolution.InterfaceDispatch.Arguments) != 0 || len(restored.Resolution.ParameterInputs) != 0 || len(restored.Resolution.Inputs.Checked.MethodSets) != 1 {
				t.Fatal("expected independent method evidence before argument binding")
			}
			for path, f := range restored.Scope.Files {
				f.Source = nil
				restored.Scope.Files[path] = f
				restored.Index.Files[path] = f
			}
			switch tc.name {
			case "no callable":
				restored.Resolution.Callables = nil
			case "no literal type":
				restored.Resolution.Inputs.Checked.LiteralTypes = nil
			}
			if err := Finish(ctx, restored, cfg.Limits); err != nil {
				t.Fatal(err)
			}
			calls := callUses(restored, "api.go")
			if len(calls) != 2 || len(calls[0].Bindings) != tc.methods || len(calls[1].Bindings) != tc.callbacks {
				t.Fatalf("unexpected restored calls: %+v", calls)
			}
			if tc.methods == 2 && calls[0].Bindings[1].Basis != "interface_argument" || tc.callbacks == 1 && calls[1].Bindings[0].Basis != "callable_argument" {
				t.Fatalf("unexpected restored proofs: %+v", calls)
			}
		})
	}
}

// +case=Speculative lookup shares one package view across production
// callers. Test callers see one extra method from the test view.
// +link=component://docs/frontend/go.md#语言能力与限制
func TestGoCheckpointMethodScopes(t *testing.T) {
	input := prepareProgram(t, map[string]string{
		"a.go":      "package p; type T struct{}; func(T) Run(){}; func A(x interface{Run()}){x.Run()}",
		"b.go":      "package p; func B(x interface{Run()}){x.Run()}",
		"c_test.go": "package p; type Fake struct{}; func(Fake) Run(){}; func C(x interface{Run()}){x.Run()}",
	})
	ctx := t.Context()
	cfg := Config{Limits: ir.Limits{Entities: 100, Relations: 200, Evidence: 300, TypeSteps: 10000, FlowSteps: 10000}}

	g, err := cfg.Begin(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	checkNoSignatures(t, g)
	var buf bytes.Buffer
	if err := g.EncodeCheckpoint(ctx, gob.NewEncoder(&buf)); err != nil {
		t.Fatal(err)
	}
	r, err := ir.DecodeCheckpoint(ctx, gob.NewDecoder(&buf), g.Plan, cfg.Limits)
	if err != nil {
		t.Fatal(err)
	}
	in := r.Resolution.Inputs.Checked
	if len(in.ScopeFiles) != 2 || len(in.MethodScopes) != 3 || in.MethodScopes["a.go"] != in.MethodScopes["b.go"] || in.MethodScopes["a.go"] == in.MethodScopes["c_test.go"] {
		t.Fatalf("scope indexes=%v, files=%v", in.MethodScopes, in.ScopeFiles)
	}
	if err := Finish(ctx, r, cfg.Limits); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]int{"a.go": 1, "b.go": 1, "c_test.go": 2} {
		if sites := callUses(r, path); len(sites) != 1 || len(sites[0].Bindings) != want || sites[0].Bindings[0].Target.Path != "a.go" || sites[0].Bindings[0].Basis != "method_name" {
			t.Fatalf("%s: unexpected fallback %+v", path, sites)
		}
	}
	delete(in.MethodScopes, "b.go")
	if err := in.Validate(t.Context(), r); err == nil {
		t.Fatal("missing scope accepted as index zero")
	}
	in.MethodScopes["b.go"] = len(in.ScopeFiles)
	if err := in.Validate(t.Context(), r); err == nil {
		t.Fatal("invalid scope index accepted")
	}
}
