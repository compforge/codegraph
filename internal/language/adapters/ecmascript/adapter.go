package ecmascript

import (
	"context"
	"fmt"
	"time"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/core"
	"github.com/buke/typescript-go-internal/v7/pkg/parser"
	"github.com/buke/typescript-go-internal/v7/pkg/tspath"

	"github.com/compforge/codegraph/internal/frontend/syntax"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/internal/language/module"
	"github.com/compforge/codegraph/internal/pass"
	"github.com/compforge/codegraph/semantics/typescript/tsgo"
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
	d.visit(file.AsNode(), 0, -1)
	d.projectModule(&f)
	syntax.CollectLexicalImports(d.layout, &f)
	f.Lexical = d.AnalyzeScopes(d.layout)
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

func Passes(language string) pass.Set {
	rules := module.Rules{Policy: Adapter{}, Library: Environment().Library}
	passes := rules.BasePasses()
	passes[pass.Exports] = exports
	if language == "typescript" || language == "tsx" {
		passes[pass.Contracts] = methodRelations
		passes[pass.Inference] = rules.Inference
		passes[pass.MemberEvidence] = receiverEvidence(rules)
	}
	return passes
}

// TS and TSX share one checker program. The language unit owning the
// project's first file requests evidence before binding references.
func receiverEvidence(rules module.Rules) pass.Func {
	return func(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
		provider := g.Scope.Resolution.TypeScriptProvider
		if provider == nil {
			provider = tsgo.New(tsgo.Project{})
		}
		var project []string
		for _, path := range g.Scope.Names {
			switch g.Scope.Files[path].Language {
			case "typescript", "tsx":
				if len(project) == 0 && path != paths[0] {
					return nil
				}
				project = append(project, path)
			}
		}
		return rules.ReceiverEvidence(ctx, g, project, limit, provider)
	}
}
