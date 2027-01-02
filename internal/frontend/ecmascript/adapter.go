package ecmascript

import (
	"context"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/core"
	"github.com/buke/typescript-go-internal/v7/pkg/parser"
	"github.com/buke/typescript-go-internal/v7/pkg/tspath"

	"github.com/compforge/codegraph/internal/compiler/analysis/flow"
	"github.com/compforge/codegraph/internal/compiler/analysis/inference"
	"github.com/compforge/codegraph/internal/compiler/analysis/module"
	"github.com/compforge/codegraph/internal/extension"
	"github.com/compforge/codegraph/internal/frontend/syntax"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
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
	name := tspath.RootedFilePath("/src/" + f.Path)
	kind := core.GetScriptKindFromFileName(name)
	if kind == core.ScriptKindUnknown {
		kind = core.ScriptKindJS
	}
	opts := ast.SourceFileParseOptions{FileName: name, PathKey: tspath.CaseSensitive.PathKey(name.AsPath())}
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
	// File identity is independent of loader mode and project configuration.
	qualified := strings.TrimSuffix(f.Path, path.Ext(f.Path))
	key := ir.NamespaceKey{Language: f.Language, Kind: pkg.Module, Anchor: f.Path, Name: strings.TrimSuffix(path.Base(f.Path), path.Ext(f.Path))}
	f.Namespace = key.Declare(qualified, ir.Span{End: len(f.Source)}, "source_namespace")
	d := Dialect{moduleSyntax: moduleSyntax{file: file}, f: &f, layout: ir.NewScopeFacts(len(f.Source)), bodies: map[*ast.Node]Span{}}
	f.MemberReceivers = map[Span]Span{}
	f.Values = &ir.ValueFlow{
		Values: map[Span]ir.ValueExpr{}, ParameterSites: map[Span][]Span{},
		Arguments: map[Span][]Span{}, FixedArity: true,
	}
	d.collectSyntax()
	d.projectModule(&f)
	syntax.CollectLexicalImports(d.layout, &f)
	f.Lexical = d.AnalyzeScopes(d.layout)
	d.projectFlow()
	d.bindDynamicImports(&f)
	syntax.BindModuleReferences(&f)
	d.bindNamespaceUses(&f)
	for i := range f.Invocations {
		inv := &f.Invocations[i]
		call := &f.Calls[inv.Ordinal]
		inv.Target = invocationTarget(f, call.Name, call.Receiver, call.Span)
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

func Pipeline() extension.Pipeline {
	rules := module.Rules{Policy: Adapter{}}
	return extension.Pipeline{
		Prepare: []extension.Pass{
			{Name: "module targets", Run: rules.ModuleTargets},
			{Name: "exports", Run: exports},
		},
		Link: []extension.Pass{
			{Name: "imports", Run: rules.Imports},
			{Name: "heritage", Run: heritage(rules)},
		},
		Bind: []extension.Pass{
			{Name: "object operands", Run: objectOperands},
			{Name: "names", Run: rules.Names},
			{Name: "inference", Run: inferMembers(rules)},
			{Name: "references", Run: rules.References},
		},
		PrepareCalls: []extension.Pass{
			{Name: "reaching definitions", Run: finishReaching},
			{Name: "receiver operands", Run: rules.PrepareCalls},
		},
		Calls: []ir.CallOperation{ir.ResolveMutableMembers, ir.BindArguments, ir.DispatchValues},
	}
}

// +spec=Receiver queries can request return summaries and definitions
// early. Call preparation solves only the remaining files.
// +link=component://docs/compiler/pipeline.md#编译顺序
func definitions(g *ir.Graph) flow.DefinitionPass {
	return flow.DefinitionPass{Effect: setterEffect(g), Refine: refineCaptures}
}

func ensureReaching(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	return definitions(g).Ensure(ctx, g, paths, limit)
}

func finishReaching(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	return definitions(g).Run(ctx, g, paths, limit)
}

func inferMembers(rules module.Rules) extension.PassFunc {
	return inference.QueryMembers(extension.MemberResolver{
		// Only the built-in checker models intermediate receiver projections.
		NeedsOperands: func(c pkg.Component) bool { return c.TypeScriptProvider == nil },
		Resolve: func(ctx context.Context, g *ir.Graph, query extension.MemberQuery, limit int) error {
			return componentMembers(ctx, g, query, limit, rules)
		},
	})
}
