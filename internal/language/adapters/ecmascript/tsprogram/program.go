// Package tsprogram owns the closed in-memory TypeScript compiler host.
package tsprogram

import (
	"github.com/buke/typescript-go-internal/v7/pkg/bundled"
	"github.com/buke/typescript-go-internal/v7/pkg/collections"
	"github.com/buke/typescript-go-internal/v7/pkg/compiler"
	"github.com/buke/typescript-go-internal/v7/pkg/core"
	"github.com/buke/typescript-go-internal/v7/pkg/tsoptions"
	"github.com/buke/typescript-go-internal/v7/pkg/vfs/vfstest"
)

// New uses the same compiler profile for the standard library and every snapshot.
func New(files map[string]string, roots []string, paths *collections.OrderedMap[string, []string]) *compiler.Program {
	opts := &core.CompilerOptions{
		Target: core.ScriptTargetES2022, Module: core.ModuleKindESNext,
		ModuleResolution: core.ModuleResolutionKindBundler, AllowImportingTsExtensions: core.TSTrue,
		Strict: core.TSTrue, SkipLibCheck: core.TSTrue, NoEmit: core.TSTrue,
		Jsx: core.JsxEmitReactJSX, Lib: []string{"lib.es2023.d.ts"}, Types: []string{},
		Paths: paths, PathsBasePath: "/src",
	}
	return compiler.NewProgram(compiler.ProgramOptions{
		Config: &tsoptions.ParsedCommandLine{ParsedConfig: &core.ParsedOptions{FileNames: roots, CompilerOptions: opts}},
		Host:   Host(files), SingleThreaded: core.TSTrue,
	})
}

// Host exposes admitted virtual files and the SDK library only.
func Host(files map[string]string) compiler.CompilerHost {
	return compiler.NewCompilerHost("/src", bundled.WrapFS(vfstest.FromMap(files, true)), bundled.LibPath(), nil, nil)
}
