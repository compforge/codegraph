// Package tsprogram owns the closed in-memory TypeScript compiler host.
package tsprogram

import (
	"context"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/bundled"
	"github.com/buke/typescript-go-internal/v7/pkg/collections"
	"github.com/buke/typescript-go-internal/v7/pkg/compiler"
	"github.com/buke/typescript-go-internal/v7/pkg/core"
	"github.com/buke/typescript-go-internal/v7/pkg/tsoptions"
	"github.com/buke/typescript-go-internal/v7/pkg/tspath"
	"github.com/buke/typescript-go-internal/v7/pkg/vfs/vfstest"
)

const GlobalSummaryFile = ".codegraph/globals.d.ts"

type summaryImport struct {
	spec, target string
	global       bool
	start        int
}

type summaryImports map[string]map[int]summaryImport

func (q *Queries) BindSummary(path string, end int, spec, file string) {
	q.BindImport(path, end, spec, "/node_modules/"+file)
}

func (q *Queries) BindImport(path string, end int, spec, target string) {
	q.bindUse(path, end, summaryImport{spec: spec, target: target})
}

func (q *Queries) BindGlobal(path string, start, end int, name string) {
	q.bindUse(path, end, summaryImport{spec: name, start: start, global: true})
}

func (q *Queries) bindUse(path string, end int, use summaryImport) {
	if q.summaries == nil {
		q.summaries = summaryImports{}
	}
	key := "/src/" + path
	if q.summaries[key] == nil {
		q.summaries[key] = map[int]summaryImport{}
	}
	q.summaries[key][end] = use
}

type summaryHost struct {
	compiler.CompilerHost
	imports summaryImports
}

// GetSourceFile returns a fresh, unbound tree. Change only decoded
// keys, preserving the source text and all byte offsets.
// +tmp:text=`SDK path mappings apply program-wide`,until=`the SDK accepts per-import resolution and scoped global bindings`
// +link=component://docs/frontend/typescript.md#声明环境
func (h summaryHost) GetSourceFile(opts ast.SourceFileParseOptions) *ast.SourceFile {
	f := h.CompilerHost.GetSourceFile(opts)
	if f == nil {
		return nil
	}
	uses := h.imports[opts.FileName.AsString()]
	ambient := opts.FileName == "/node_modules/"+GlobalSummaryFile
	renameGlobals := ambient
	for _, use := range uses {
		if use.global {
			renameGlobals = true
			break
		}
	}
	if renameGlobals {
		// A private symbol key can never be spelled as a TS identifier, even
		// using Unicode escapes. Rename only approved standalone references
		// and their fresh declarations. A shorthand also defines a public key.
		var visit func(*ast.Node) bool
		visit = func(n *ast.Node) bool {
			if ast.IsIdentifier(n) && n.Parent != nil {
				rename := false
				if ambient {
					rename = (ast.IsVariableDeclaration(n.Parent) || ast.IsTypeAliasDeclaration(n.Parent) && ast.IsModuleBlock(n.Parent.Parent)) && n.Parent.Name() == n
				} else if use := uses[n.End()]; use.global && use.spec == n.Text() && n.End()-len(use.spec) == use.start {
					rename = !ast.IsIdentifierName(n) && !ast.IsShorthandPropertyAssignment(n.Parent)
				}
				if rename {
					n.AsIdentifier().Text = "@codegraph/global/" + n.Text()
				}
			}
			return n.ForEachChild(visit)
		}
		f.ForEachChild(visit)
	}
	if len(uses) > 0 {
		for _, n := range f.Imports() {
			use, ok := uses[n.End()]
			if !ok || use.global || !ast.IsStringLiteral(n) || n.Text() != use.spec || n.Parent == nil {
				continue
			}
			// An inline import type wraps its specifier in a LiteralType.
			// Runtime import calls must keep their original module keys.
			decl := ast.TryGetImportFromModuleSpecifier(n)
			if decl != nil && (ast.IsImportDeclaration(decl) || ast.IsExportDeclaration(decl) || ast.IsImportTypeNode(decl)) {
				n.AsStringLiteral().Text = use.target
			}
		}
	}
	return f
}

// New uses the same compiler profile for the standard library and every snapshot.
func New(ctx context.Context, host compiler.CompilerHost, roots []tspath.RootedFilePath, paths *collections.OrderedMap[string, []string]) (*compiler.Program, error) {
	opts := &core.CompilerOptions{
		Target: core.ScriptTargetES2022, Module: core.ModuleKindESNext,
		ModuleResolution: core.ModuleResolutionKindBundler, AllowImportingTsExtensions: core.TSTrue,
		AllowJs: core.TSTrue, Strict: core.TSTrue, SkipLibCheck: core.TSTrue, NoEmit: core.TSTrue,
		Jsx: core.JsxEmitReactJSX, Lib: []string{"lib.es2023.d.ts"}, Types: []string{},
		Paths: paths, PathsBasePath: "/src",
	}
	return compiler.NewProgram(ctx, compiler.ProgramOptions{
		ProgramConfig: compiler.ProgramConfig{
			Config:         tsoptions.NewParsedCommandLine(opts, roots, nil, "/src", tspath.CaseSensitive),
			SingleThreaded: core.TSTrue,
		},
		ProgramHosts: compiler.ProgramHosts{Host: host},
	})
}

// Host exposes admitted virtual files and the SDK library only.
func Host(files map[string]string) compiler.CompilerHost {
	return compiler.NewCompilerHost(bundled.WrapFS(vfstest.FromMap(files, tspath.CaseSensitive)), bundled.LibPath(), nil, nil, nil)
}
