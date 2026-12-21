package ecmascript

import (
	"context"
	"fmt"
	"time"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/core"
	"github.com/buke/typescript-go-internal/v7/pkg/parser"
	"github.com/buke/typescript-go-internal/v7/pkg/tspath"
	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"

	"github.com/compforge/codegraph/internal/analysis/flow"
	"github.com/compforge/codegraph/internal/analysis/types"
	"github.com/compforge/codegraph/internal/frontend/syntax"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/internal/language/adapters"
	"github.com/compforge/codegraph/internal/language/module"
	"github.com/compforge/codegraph/internal/pass"
	"github.com/compforge/codegraph/semantics/typescript/tsgo"
)

type Adapter struct{}

// Extract parses one admitted file without a project or a module search.
// Both parsers share the document budget. Only detached facts leave the adapter.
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
	if timeout -= time.Since(start); timeout <= 0 {
		return f, context.DeadlineExceeded
	}
	if problems := file.Diagnostics(); len(problems) > 0 {
		return f, fmt.Errorf("parse %s: TypeScript syntax error TS%d at byte %d", f.Path, problems[0].Code(), problems[0].Pos())
	}
	dialect := &Dialect{moduleSyntax: moduleSyntax{file: file}}
	if onlyModuleItems(file) {
		for _, stmt := range file.Statements.Nodes {
			dialect.staticItems(&f, stmt)
		}
		scopes := ir.NewScopeFacts(len(f.Source))
		syntax.CollectLexicalImports(scopes, &f)
		f.Lexical = dialect.AnalyzeScopes(scopes)
		return f, ctx.Err()
	}
	return adapters.FromTree(dialect.extract)(ctx, f, timeout)
}

// +spec=Static imports and re-exports are complete SDK facts. Only files
// containing other syntax require a second tree for declarations and flow.
// +link=component://docs/frontend.md
func onlyModuleItems(file *ast.SourceFile) bool {
	for _, stmt := range file.Statements.Nodes {
		if !ast.IsAnyImportOrReExport(stmt) || ast.GetExternalModuleName(stmt) == nil {
			return false
		}
	}
	return true
}

func (dialect *Dialect) extract(ctx context.Context, f Facts, tree *gts.Tree, entry grammars.LangEntry) (Facts, error) {
	f, extracted, err := (syntax.ModuleExtractor{Dialect: dialect}).Extract(ctx, f, tree, entry)
	if err == nil {
		dialect.bindDynamicImports(&f)
		bindNamespaceUses(&f, dialect.exported)
		extractValues(&f, tree, extracted)
		if f.Language == "typescript" || f.Language == "tsx" {
			f.StructuredFlow = extractFlow(&f, tree)
		}
		err = extractInvocations(ctx, &f, tree, extracted)
	}
	return f, err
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
		passes[pass.ControlFlow] = flow.Lower
		passes[pass.ReachingDefinitions] = flow.FindReachingDefinitions
		passes[pass.MemberFlow] = flow.FindMemberFlow
		passes[pass.GuardOperands] = rules.GuardOperands
		passes[pass.FlowConditions] = flow.FindConditions
		passes[pass.TypeNarrowing] = types.NarrowReceivers
		passes[pass.Contracts] = methodRelations
		passes[pass.Signatures] = rules.Signatures
		passes[pass.Inference] = rules.Inference
		passes[pass.Arguments] = flow.BindArguments
		passes[pass.Dispatch] = module.Dispatch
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
