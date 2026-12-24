package ecmascript

import (
	"context"
	"fmt"
	"time"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/core"
	"github.com/buke/typescript-go-internal/v7/pkg/parser"
	"github.com/buke/typescript-go-internal/v7/pkg/tspath"

	"github.com/compforge/codegraph/internal/analysis/flow"
	"github.com/compforge/codegraph/internal/frontend/syntax"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/internal/language/module"
	"github.com/compforge/codegraph/internal/pass"
)

type Adapter struct{}

// Extract parses one admitted file without a project or a module search.
// Only detached facts leave the adapter.
func Extract(ctx context.Context, f Facts, timeout time.Duration) (Facts, error) {
	if err := ctx.Err(); err != nil {
		return f, err
	}
	if timeout <= 0 {
		return f, context.DeadlineExceeded
	}
	start := time.Now()
	name := "/src/" + f.Path
	kind := core.GetScriptKindFromFileName(name)
	if kind == core.ScriptKindUnknown {
		kind = core.ScriptKindJS
	}
	opts := ast.SourceFileParseOptions{FileName: name, Path: tspath.Path(name)}
	source := string(f.Source)
	file := parser.ParseSourceFile(opts, source, kind)
	// A generic arrow can be read as JSX in a partial TSX document.
	// Accept only a complete alternative parse within the same budget.
	if kind == core.ScriptKindTSX && len(file.Diagnostics()) > 0 && ctx.Err() == nil && time.Since(start) < timeout {
		if ts := parser.ParseSourceFile(opts, source, core.ScriptKindTS); len(ts.Diagnostics()) == 0 {
			file = ts
		}
	}
	if err := ctx.Err(); err != nil {
		return f, err
	}
	if time.Since(start) >= timeout {
		return f, context.DeadlineExceeded
	}
	if problems := file.Diagnostics(); len(problems) > 0 {
		return f, fmt.Errorf("parse %s: TypeScript syntax error TS%d at byte %d", f.Path, problems[0].Code(), problems[0].Pos())
	}
	d := Dialect{moduleSyntax: moduleSyntax{file: file}, f: &f, layout: ir.NewScopeFacts(len(f.Source))}
	f.MemberReceivers = map[Span]Span{}
	f.Values = &ir.ValueFlow{Values: map[Span]ir.ValueExpr{}}
	if f.Language == "typescript" || f.Language == "tsx" {
		d.bodies = map[*ast.Node]Span{}
		f.Values.ParameterSites = map[Span][]Span{}
		f.Values.Arguments = map[Span][]Span{}
		f.Values.FixedArity = true
	}
	d.visit(file.AsNode(), 0, -1)
	d.projectModule(&f)
	syntax.CollectLexicalImports(d.layout, &f)
	f.Lexical = d.AnalyzeScopes(d.layout)
	if d.bodies != nil {
		d.projectFlow()
	}
	d.bindDynamicImports(&f)
	bindNamespaceUses(&f, d.exported)
	syntax.BindModuleReferences(&f)
	for i := range f.Invocations {
		inv := &f.Invocations[i]
		inv.Target = invocationTarget(f, inv.Name, inv.Receiver, inv.Span)
	}
	if time.Since(start) >= timeout {
		return f, context.DeadlineExceeded
	}
	return f, ctx.Err()
}

func (Adapter) Compatible(lang string) bool {
	return lang == "javascript" || lang == "typescript" || lang == "tsx"
}

func (Adapter) ImportConfidence(imp ir.Import, n int) ir.Confidence {
	if n > 1 {
		return ir.Constrained
	}
	return ir.Exact
}

func (Adapter) NestedImport(imp ir.Import) bool { return false }

func Passes(language string) pass.Plan {
	rules := module.Rules{Policy: Adapter{}}
	bind := []pass.Step{
		{Name: "names", Run: rules.Names},
		{Name: "references", Run: rules.References},
	}
	calls := []pass.Step{{Name: "calls", Run: rules.Calls}}
	if language == "typescript" {
		// Receiver selection stays entirely with the SDK. Only callable
		// resolution needs local definitions and complete return summaries.
		calls = []pass.Step{
			{Name: "control flow", Run: flow.Lower},
			{Name: "reaching definitions", Run: flow.FindReachingDefinitions},
			{Name: "calls", Run: memberCalls(rules)},
			{Name: "arguments", Run: flow.BindArguments},
			{Name: "dispatch", Run: dispatch},
		}
		bind = []pass.Step{
			{Name: "names", Run: rules.Names},
			{Name: "inference", Run: inferMembers(rules)},
			{Name: "references", Run: rules.References},
		}
	}
	return pass.Plan{
		Prepare: []pass.Step{
			{Name: "module targets", Run: rules.ModuleTargets},
			{Name: "exports", Run: exports},
		},
		Link: []pass.Step{
			{Name: "imports", Run: rules.Imports},
			{Name: "heritage", Run: heritage(rules)},
		},
		Bind:  bind,
		Calls: calls,
	}
}

func inferMembers(rules module.Rules) pass.Func {
	return func(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
		return projectMembers(ctx, g, paths, limit, rules)
	}
}
