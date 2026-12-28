package python

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/tamnd/gopy/ast"
	"github.com/tamnd/gopy/parser"

	"github.com/compforge/codegraph/internal/compiler/analysis/flow"
	"github.com/compforge/codegraph/internal/compiler/analysis/module"
	"github.com/compforge/codegraph/internal/compiler/analysis/types"
	"github.com/compforge/codegraph/internal/extension"
	"github.com/compforge/codegraph/internal/frontend/syntax"
	"github.com/compforge/codegraph/internal/ir"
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
	// Use the same byte input as the token pass. Gopy handles the BOM
	// and supplies a final newline in file mode.
	node, err := parser.ParseBytes(f.Source, f.Path, parser.ModeFile)
	if err != nil {
		return f, fmt.Errorf("parse %s: %w", f.Path, err)
	}
	mod := node.(*ast.Module)
	d := Dialect{f: &f, layout: ir.NewScopeFacts(len(f.Source)), blocks: compileScopes(f, mod), scopes: compilerScopes{}, namedValues: map[Span]Span{}}
	f.MemberReceivers = map[Span]Span{}
	d.tokens()
	f.Statements = d.statements(mod.Body, 0, -1)
	syntax.CollectLexicalImports(d.layout, &f)
	f.Lexical = d.AnalyzeScopes(d.layout)
	syntax.BindModuleReferences(&f)
	d.retainCapturedLocals(&f)
	d.bindNamedValues(&f)
	f.StructuredFlow = d.extractFlow()
	limitContext(&f)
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

func Pipeline() extension.Pipeline {
	rules := module.Rules{Policy: Adapter{}}
	return extension.Pipeline{
		Prepare: []extension.Pass{
			{Name: "control flow", Run: flow.Lower},
			{Name: "reaching definitions", Run: flow.FindReachingDefinitions},
			{Name: "module targets", Run: rules.ModuleTargets},
			{Name: "exports", Run: exports},
		},
		Link: []extension.Pass{
			{Name: "imports", Run: rules.Imports},
			{Name: "heritage", Run: rules.Heritage},
		},
		Bind: []extension.Pass{
			{Name: "names", Run: rules.Names},
			{Name: "guard operands", Run: rules.GuardOperands},
			{Name: "flow conditions", Run: flow.FindConditions},
			{Name: "type narrowing", Run: types.NarrowReceivers},
			{Name: "inference", Run: rules.Inference},
			{Name: "references", Run: rules.References},
		},
		PrepareCalls: []extension.Pass{{Name: "receiver operands", Run: rules.PrepareCalls}},
		Calls:        []ir.CallOperation{ir.ResolveModule},
	}
}
