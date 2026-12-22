package python

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/tamnd/gopy/ast"
	"github.com/tamnd/gopy/parser"

	"github.com/compforge/codegraph/internal/analysis/flow"
	"github.com/compforge/codegraph/internal/analysis/types"
	"github.com/compforge/codegraph/internal/frontend/syntax"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/internal/language/module"
	"github.com/compforge/codegraph/internal/pass"
)

type Adapter struct{}

// Extract gets lexical classifications from the compiler. The syntax
// projection also supplies precise token ranges, comments and control flow.
func Extract(ctx context.Context, f Facts, timeout time.Duration) (Facts, error) {
	if err := ctx.Err(); err != nil {
		return f, err
	}
	if timeout <= 0 {
		return f, context.DeadlineExceeded
	}
	start := time.Now()
	// Gopy file mode expects a final NEWLINE even for a partial buffer.
	source := string(f.Source)
	if !strings.HasSuffix(source, "\n") {
		source += "\n"
	}
	mod, err := parser.ParseString(source, f.Path, parser.ModeFile)
	if err != nil {
		return f, fmt.Errorf("parse %s: %w", f.Path, err)
	}
	d := Dialect{f: &f, layout: ir.NewScopeFacts(len(f.Source)), blocks: compileScopes(f, mod), scopes: compilerScopes{}, namedValues: map[Span]Span{}}
	f.MemberReceivers = map[Span]Span{}
	d.tokens()
	f.Statements = d.statements(mod.(*ast.Module).Body, 0, -1)
	syntax.CollectLexicalImports(d.layout, &f)
	f.Lexical = d.AnalyzeScopes(d.layout)
	syntax.BindModuleReferences(&f)
	retainCapturedLocals(&f)
	d.bindNamedValues(&f)
	f.StructuredFlow = extractFlow(&f)
	if time.Since(start) >= timeout {
		return f, context.DeadlineExceeded
	}
	return f, ctx.Err()
}

func (Adapter) Compatible(lang string) bool { return lang == "python" }

func (Adapter) ImportConfidence(imp ir.Import, n int) ir.Confidence {
	if n > 1 || imp.Relative == 0 {
		return ir.Constrained
	}
	return ir.Exact
}

func (Adapter) NestedImport(imp ir.Import) bool {
	return imp.Alias == "" && strings.Contains(imp.Path, ".")
}

func Passes() pass.Set {
	rules := module.Rules{Policy: Adapter{}}
	passes := rules.BasePasses()
	passes[pass.ControlFlow] = flow.Lower
	passes[pass.ReachingDefinitions] = flow.FindReachingDefinitions
	passes[pass.Exports] = exports
	passes[pass.GuardOperands] = rules.GuardOperands
	passes[pass.FlowConditions] = flow.FindConditions
	passes[pass.TypeNarrowing] = types.NarrowReceivers
	passes[pass.Inference] = rules.Inference
	return passes
}
