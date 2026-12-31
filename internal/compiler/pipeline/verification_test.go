package pipeline

import (
	"bytes"
	"context"
	"encoding/gob"
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/extension"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

func verificationConfig() Config {
	return Config{Limits: ir.Limits{Entities: 100, Relations: 100, Evidence: 100, TypeSteps: 1000, FlowSteps: 1000}}
}

// +case=Missing call operands fail before discovery, even with debugging off.
// +link=component://docs/compiler/pipeline.md#阶段验证与调试
func TestVerifyCallPreparation(t *testing.T) {
	for _, name := range []string{"checked", "module", "binding"} {
		t.Run(name, func(t *testing.T) {
			input := prepareProgram(t, map[string]string{"a.go": "package p; func Run(){Missing()}"})
			pipeline := &input.Units[0].Pipeline
			ctx := t.Context()
			var want string
			switch name {
			case "checked":
				pipeline.PrepareCalls = nil
				want = "call preparation: verify call inputs: missing checked application"
			case "module":
				pipeline.PrepareCalls = append(pipeline.PrepareCalls, extension.Pass{Name: "bad operand", Run: func(_ context.Context, g *ir.Graph, _ []string, _ int) error {
					g.Resolution.Inputs.Modules.Shadowed = map[ir.SourceLocation]bool{{Path: "missing.ts"}: true}
					return nil
				}})
				want = "call preparation: verify call inputs: missing.ts: invalid shadowed callee"
			case "binding":
				ctx = WithDebug(ctx, pkg.CompilerDebug{VerifyPhases: true})
				pipeline.Bind = append(pipeline.Bind, extension.Pass{Name: "bad selection", Run: func(_ context.Context, g *ir.Graph, _ []string, _ int) error {
					g.Selections[ir.SourceLocation{Path: "a.go"}] = ir.Selection{Parts: []ir.Selection{{Members: []ir.MethodTarget{{BindingTarget: ir.BindingTarget{Ref: ir.DocumentRef("a.go"), Confidence: ir.Exact}}}}}}
					return nil
				}})
				want = "binding and inference: verify: selection"
			}
			if g, err := verificationConfig().Begin(ctx, input); g != nil || err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("expected %s, got %v", want, err)
			}
		})
	}
}

func preparedCallGraph(t *testing.T) *ir.Graph {
	t.Helper()
	input := prepareProgram(t, map[string]string{"a.go": "package p; func Run(){Missing()}"})
	g, err := verificationConfig().Begin(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestVerifyRestoredCallInputs(t *testing.T) {
	ctx := t.Context()
	g := preparedCallGraph(t)
	g.Resolution.Inputs.Checked.Applications = nil
	var buf bytes.Buffer
	if err := g.EncodeCheckpoint(ctx, gob.NewEncoder(&buf)); err != nil {
		t.Fatal(err)
	}
	if restored, err := ir.DecodeCheckpoint(ctx, gob.NewDecoder(&buf), g.Plan, verificationConfig().Limits); restored != nil || err == nil || !strings.Contains(err.Error(), "missing checked application") {
		t.Fatalf("expected missing checked application, got %v", err)
	}
}

func TestVerifyCallTarget(t *testing.T) {
	ctx := t.Context()
	g := preparedCallGraph(t)
	g.Calls["a.go"][0].Targets = []ir.UseBinding{{Target: ir.DeclarationRef("absent.go", 0), Roles: ir.RoleCall, Evidence: ir.Evidence{Confidence: ir.Exact}}}
	if err := g.VerifyCalls(ctx); err == nil || !strings.Contains(err.Error(), "invalid call target") {
		t.Fatalf("expected invalid call target, got %v", err)
	}
}
