// Package tsprogram owns the closed in-memory TypeScript compiler host.
package tsprogram

import (
	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/bundled"
	"github.com/buke/typescript-go-internal/v7/pkg/collections"
	"github.com/buke/typescript-go-internal/v7/pkg/compiler"
	"github.com/buke/typescript-go-internal/v7/pkg/core"
	"github.com/buke/typescript-go-internal/v7/pkg/tsoptions"
	"github.com/buke/typescript-go-internal/v7/pkg/vfs/vfstest"
)

// New uses the same compiler profile for the standard library and every snapshot.
func New(files map[string]string, roots []string, paths *collections.OrderedMap[string, []string]) *compiler.Program {
	return newProgram(Host(files), roots, paths)
}

const GlobalSummaryFile = ".codegraph/globals.d.ts"

type summaryImport struct {
	spec, target string
	global       bool
	start        int
}

type summaryImports map[string]map[int]summaryImport

func (b *Batch) BindSummary(path string, end int, spec, file string) {
	b.BindImport(path, end, spec, "/node_modules/"+file)
}

func (b *Batch) BindImport(path string, end int, spec, target string) {
	b.bindUse(path, end, summaryImport{spec: spec, target: target})
}

func (b *Batch) BindGlobal(path string, start, end int, name string) {
	b.bindUse(path, end, summaryImport{spec: name, start: start, global: true})
}

func (b *Batch) bindUse(path string, end int, use summaryImport) {
	if b.summaries == nil {
		b.summaries = summaryImports{}
	}
	key := "/src/" + path
	if b.summaries[key] == nil {
		b.summaries[key] = map[int]summaryImport{}
	}
	b.summaries[key][end] = use
}

type summaryHost struct {
	compiler.CompilerHost
	imports summaryImports
}

// GetSourceFile returns a fresh, unbound tree. Change only decoded
// keys, preserving the source text and all byte offsets.
// +tmp:text=`v7.0.2 path mappings apply program-wide`,until=`the SDK accepts per-import resolution and scoped global bindings`
// +link=component://docs/languages.md#声明环境
func (h summaryHost) GetSourceFile(opts ast.SourceFileParseOptions) *ast.SourceFile {
	f := h.CompilerHost.GetSourceFile(opts)
	if f == nil {
		return nil
	}
	uses := h.imports[opts.FileName]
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

func newProgram(host compiler.CompilerHost, roots []string, paths *collections.OrderedMap[string, []string]) *compiler.Program {
	opts := &core.CompilerOptions{
		Target: core.ScriptTargetES2022, Module: core.ModuleKindESNext,
		ModuleResolution: core.ModuleResolutionKindBundler, AllowImportingTsExtensions: core.TSTrue,
		AllowJs: core.TSTrue, Strict: core.TSTrue, SkipLibCheck: core.TSTrue, NoEmit: core.TSTrue,
		Jsx: core.JsxEmitReactJSX, Lib: []string{"lib.es2023.d.ts"}, Types: []string{},
		Paths: paths, PathsBasePath: "/src",
	}
	return compiler.NewProgram(compiler.ProgramOptions{
		Config: &tsoptions.ParsedCommandLine{ParsedConfig: &core.ParsedOptions{FileNames: roots, CompilerOptions: opts}},
		Host:   host, SingleThreaded: core.TSTrue,
	})
}

// Host exposes admitted virtual files and the SDK library only.
func Host(files map[string]string) compiler.CompilerHost {
	return compiler.NewCompilerHost("/src", bundled.WrapFS(vfstest.FromMap(files, true)), bundled.LibPath(), nil, nil)
}
