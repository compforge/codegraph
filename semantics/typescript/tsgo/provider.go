// Package tsgo supplies TypeScript checker evidence from a virtual project.
package tsgo

import (
	"context"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/bundled"
	"github.com/buke/typescript-go-internal/v7/pkg/checker"
	"github.com/buke/typescript-go-internal/v7/pkg/collections"
	"github.com/buke/typescript-go-internal/v7/pkg/compiler"
	"github.com/buke/typescript-go-internal/v7/pkg/core"
	"github.com/buke/typescript-go-internal/v7/pkg/scanner"
	"github.com/buke/typescript-go-internal/v7/pkg/tsoptions"
	"github.com/buke/typescript-go-internal/v7/pkg/vfs/vfstest"

	"github.com/compforge/codegraph/pkg"
)

// Environment is the JSON output of declarations.mjs --environment.
// Pass Declarations to the shared binder and Project to New for the checker.
// +link=component://docs/languages.md#声明环境
type Environment struct {
	Declarations pkg.TypeScriptDeclarations `json:"declarations"`
	Project      Project                    `json:"project"`
}

// Project describes supplemental files outside the admitted snapshot.
// Files and Roots use paths relative to /node_modules. Paths provides
// TypeScript import mappings relative to /src, the admitted source tree.
type Project struct {
	Files map[string]string   `json:"files"`
	Roots []string            `json:"roots"`
	Paths map[string][]string `json:"paths"`
}

// New freezes the supplied environment. Each invocation builds a new program
// from the current TS and TSX sources and the SDK's embedded ES2023 library.
func New(project Project) pkg.ReceiverProvider {
	p := Project{Files: maps.Clone(project.Files), Roots: slices.Clone(project.Roots), Paths: maps.Clone(project.Paths)}
	for name, targets := range p.Paths {
		p.Paths[name] = slices.Clone(targets)
	}
	return p.receivers
}

func validPath(name string) bool {
	return fs.ValidPath(name) && name != "." && !strings.ContainsRune(name, '\\')
}

func (p Project) program(project pkg.ReceiverProject) (*compiler.Program, error) {
	sources := project.Sources
	files := make(map[string]string, len(p.Files)+len(sources))
	roots := make([]string, 0, len(sources)+len(p.Roots))
	for name, source := range sources {
		if !validPath(name) {
			return nil, fmt.Errorf("invalid TypeScript source path %q", name)
		}
		files["/src/"+name] = source
		roots = append(roots, "/src/"+name)
	}
	slices.Sort(roots)
	for name, data := range p.Files {
		if !validPath(name) {
			return nil, fmt.Errorf("invalid TypeScript dependency path %q", name)
		}
		files["/node_modules/"+name] = data
	}
	// The SDK's in-memory host panics on a file used as a directory.
	for name := range files {
		for parent := path.Dir(name); parent != "/"; parent = path.Dir(parent) {
			if _, exists := files[parent]; exists {
				return nil, fmt.Errorf("TypeScript project file %q is also a directory", parent)
			}
		}
	}
	for _, name := range p.Roots {
		if _, ok := p.Files[name]; !ok {
			return nil, fmt.Errorf("missing TypeScript dependency root %q", name)
		}
		roots = append(roots, "/node_modules/"+name)
	}
	paths := new(collections.OrderedMap[string, []string])
	var patterns []core.Pattern
	for _, name := range slices.Sorted(maps.Keys(p.Paths)) {
		paths.Set(name, p.Paths[name])
		if pattern := core.TryParsePattern(name); pattern.IsValid() && pattern.StarIndex >= 0 {
			patterns = append(patterns, pattern)
		}
	}
	// +spec=Workspace entries belong to this build only. Respect exact and
	// wildcard caller mappings, then check each import against the program.
	// +link=component://docs/compiler.md#编译器提供的接收者类型
	for _, name := range slices.Sorted(maps.Keys(project.Workspace)) {
		target := project.Workspace[name]
		if _, ok := sources[target]; !ok {
			continue
		}
		if _, set := p.Paths[name]; set || slices.ContainsFunc(patterns, func(pattern core.Pattern) bool { return pattern.Matches(name) }) {
			continue
		}
		paths.Set(name, []string{"/src/" + target})
	}
	opts := &core.CompilerOptions{
		Target: core.ScriptTargetES2022, Module: core.ModuleKindESNext,
		ModuleResolution: core.ModuleResolutionKindBundler, AllowImportingTsExtensions: core.TSTrue,
		Strict: core.TSTrue, SkipLibCheck: core.TSTrue, NoEmit: core.TSTrue,
		Jsx: core.JsxEmitReactJSX, Lib: []string{"lib.es2023.d.ts"}, Types: []string{},
		Paths: paths, PathsBasePath: "/src",
	}
	host := compiler.NewCompilerHost("/src", bundled.WrapFS(vfstest.FromMap(files, true)), bundled.LibPath(), nil, nil)
	return compiler.NewProgram(compiler.ProgramOptions{
		Config: &tsoptions.ParsedCommandLine{ParsedConfig: &core.ParsedOptions{FileNames: roots, CompilerOptions: opts}},
		Host:   host, SingleThreaded: core.TSTrue,
	}), nil
}

func (p Project) receivers(ctx context.Context, project pkg.ReceiverProject, sites []pkg.MemberSite) (map[pkg.MemberSite]pkg.ReceiverType, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sources := project.Sources
	program, err := p.program(project)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	blocked := conflictingImports(program, project.Imports)
	c, release := program.GetTypeChecker(ctx)
	defer release()
	wanted := make(map[pkg.MemberSite]bool, len(sites))
	files := map[string]bool{}
	for _, site := range sites {
		wanted[site] = true
		files[site.Path] = true
	}
	out := map[pkg.MemberSite]pkg.ReceiverType{}
	for _, path := range slices.Sorted(maps.Keys(files)) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		sf := program.GetSourceFile("/src/" + path)
		if sf == nil || blocked[sf.FileName()] || sf.Text() != sources[path] {
			continue
		}
		var visit func(*ast.Node) bool
		visit = func(n *ast.Node) bool {
			if ctx.Err() != nil {
				return true
			}
			if ast.IsPropertyAccessExpression(n) && ast.IsIdentifier(n.Name()) {
				recv := n.AsPropertyAccessExpression().Expression
				name := n.Name()
				site := pkg.MemberSite{Path: path, Name: name.Text(),
					StartByte: scanner.GetTokenPosOfNode(name, sf, false), EndByte: name.End(),
					ReceiverStartByte: scanner.GetTokenPosOfNode(recv, sf, false), ReceiverEndByte: recv.End()}
				if wanted[site] {
					if typ, ok := receiverType(program, c, recv, name); ok {
						out[site] = typ
					}
				}
			}
			return n.ForEachChild(visit)
		}
		sf.ForEachChild(visit)
	}
	return out, ctx.Err()
}

// +spec=Explicit import decisions constrain checker evidence. When a
// resolution disagrees, decline the file and its transitive importers.
// +link=component://docs/compiler.md#编译器提供的接收者类型
func conflictingImports(program *compiler.Program, imports map[string]map[string]string) map[string]bool {
	if len(imports) == 0 {
		return nil
	}
	users := map[string][]string{}
	var pending []string
	for _, file := range program.SourceFiles() {
		name := file.FileName()
		want := imports[strings.TrimPrefix(name, "/src/")]
		matched := make(map[string]bool)
		conflict := false
		for _, spec := range file.Imports() {
			resolved := program.GetResolvedModuleFromModuleSpecifier(file, spec)
			target := ""
			if resolved != nil && resolved.ResolvedFileName != "" {
				target = resolved.ResolvedFileName
				users[target] = append(users[target], name)
			}
			if expected, ok := want[spec.Text()]; ok {
				if expected == "" || target != "/src/"+expected {
					conflict = true
				}
				matched[spec.Text()] = true
			}
		}
		if conflict || len(matched) != len(want) {
			pending = append(pending, name)
		}
	}
	blocked := map[string]bool{}
	for len(pending) > 0 {
		name := pending[0]
		pending = pending[1:]
		if blocked[name] {
			continue
		}
		blocked[name] = true
		pending = append(pending, users[name]...)
	}
	return blocked
}

// +spec=All declarations behind a member must agree on its origin. A
// property can establish a read even when its value has no known type.
// +link=component://docs/compiler.md#编译器提供的接收者类型
func receiverType(p *compiler.Program, c *checker.Checker, recv, name *ast.Node) (pkg.ReceiverType, bool) {
	t := c.GetTypeAtLocation(recv)
	if t.Flags()&(checker.TypeFlagsAnyOrUnknown|checker.TypeFlagsNever) != 0 ||
		c.IsNullableType(t) && !ast.IsOptionalChainRoot(name.Parent) || conflictingReceiver(c, recv) {
		return pkg.ReceiverType{}, false
	}
	sym := c.GetSymbolAtLocation(name)
	if sym == nil || sym.Flags&ast.SymbolFlagsOptional != 0 {
		return pkg.ReceiverType{}, false
	}
	if t.IsClass() {
		if proof, ok := classReceiver(c, t, recv, sym); ok {
			return proof, true
		}
	}
	var origin pkg.TargetOrigin
	method := true
	for _, root := range c.GetRootSymbols(sym) {
		if len(root.Declarations) == 0 || root.Flags&ast.SymbolFlagsOptional != 0 {
			return pkg.ReceiverType{}, false
		}
		for _, d := range root.Declarations {
			file := ast.GetSourceFileOfNode(d)
			if file == nil || !file.IsDeclarationFile || bindingError(file, d) {
				return pkg.ReceiverType{}, false
			}
			var from pkg.TargetOrigin
			switch {
			case bundled.IsBundled(file.FileName()) && p.IsSourceFileDefaultLibrary(file.Path()):
				from = pkg.OriginBuiltin
			case strings.HasPrefix(file.FileName(), "/node_modules/"):
				from = pkg.OriginExternal
			default:
				return pkg.ReceiverType{}, false
			}
			if origin != "" && origin != from {
				return pkg.ReceiverType{}, false
			}
			origin = from
			switch {
			case ast.IsMethodDeclaration(d), ast.IsMethodSignatureDeclaration(d):
			case ast.IsPropertyDeclaration(d), ast.IsPropertySignatureDeclaration(d):
				if len(root.Declarations) != 1 {
					return pkg.ReceiverType{}, false
				}
				method = false
			default:
				return pkg.ReceiverType{}, false
			}
		}
	}
	// Keep the existing receiver proof when the SDK can supply one.
	// Other members need no fabricated receiver or modeled result type.
	if origin == pkg.OriginBuiltin {
		switch {
		case t.Flags()&checker.TypeFlagsStringLike != 0:
			return pkg.ReceiverType{Builtin: "string"}, true
		case t.Flags()&checker.TypeFlagsNumberLike != 0:
			return pkg.ReceiverType{Builtin: "number"}, true
		case t.Flags()&checker.TypeFlagsBooleanLike != 0:
			return pkg.ReceiverType{Builtin: "boolean"}, true
		case c.IsArrayType(t):
			return pkg.ReceiverType{Builtin: "?[]"}, true
		}
	}
	return pkg.ReceiverType{MemberOrigin: origin, Method: method}, origin != ""
}

// +why=The checker can recover a return type even after an invalid generic
// call or a write through an alias. A directly imported function with a
// fixed return annotation has an independent contract across documents.
func importedResult(c *checker.Checker, recv *ast.Node) *ast.Node {
	if !ast.IsCallExpression(recv) || !ast.IsIdentifier(recv.Expression()) {
		return nil
	}
	alias := c.GetSymbolAtLocation(recv.Expression())
	if alias == nil || alias.Flags&ast.SymbolFlagsAlias == 0 || len(alias.Declarations) != 1 {
		return nil
	}
	fn := c.GetAliasedSymbol(alias)
	if fn == nil || len(fn.Declarations) != 1 || c.GetTypeOnlyAliasDeclaration(alias) != nil {
		return nil
	}
	d := fn.Declarations[0]
	if !ast.IsFunctionDeclaration(d) || d.Name() == nil || len(d.TypeParameters()) != 0 || d.Type() == nil ||
		ast.GetSourceFileOfNode(d) == ast.GetSourceFileOfNode(recv) {
		return nil
	}
	return d
}

func sourceName(decl *ast.Node) pkg.Location {
	file := ast.GetSourceFileOfNode(decl)
	if file == nil || !strings.HasPrefix(file.FileName(), "/src/") || len(file.BindDiagnostics()) != 0 {
		return pkg.Location{}
	}
	return pkg.Location{Path: strings.TrimPrefix(file.FileName(), "/src/"),
		StartByte: scanner.GetTokenPosOfNode(decl.Name(), file, false), EndByte: decl.Name().End()}
}

// +spec=Only accept a unique instance method on its declaring class.
// A structural match, inherited member or external declaration is insufficient.
// +link=component://docs/compiler.md#编译器提供的接收者类型
func classReceiver(c *checker.Checker, t *checker.Type, recv *ast.Node, member *ast.Symbol) (pkg.ReceiverType, bool) {
	class := t.Symbol()
	fn := importedResult(c, recv)
	if class == nil || len(class.Declarations) != 1 || fn == nil {
		return pkg.ReceiverType{}, false
	}
	decl := class.Declarations[0]
	if !ast.IsClassDeclaration(decl) || decl.Name() == nil || !ast.IsIdentifier(decl.Name()) {
		return pkg.ReceiverType{}, false
	}
	roots := c.GetRootSymbols(member)
	if len(roots) != 1 || len(roots[0].Declarations) != 1 {
		return pkg.ReceiverType{}, false
	}
	method := roots[0].Declarations[0]
	if !ast.IsMethodDeclaration(method) || method.Parent != decl || ast.IsStatic(method) {
		return pkg.ReceiverType{}, false
	}
	proof := pkg.ReceiverType{Class: sourceName(decl), Function: sourceName(fn), CalleeEndByte: recv.Expression().End()}
	return proof, proof.Class.Path != "" && proof.Function.Path != ""
}

// +why=Checker recovery can select the first of incompatible declarations.
// Reject merged properties and binding failures on the receiver chain only.
func conflictingReceiver(c *checker.Checker, recv *ast.Node) bool {
	for {
		if ast.IsParenthesizedExpression(recv) || ast.IsNonNullExpression(recv) {
			recv = recv.Expression()
			continue
		}
		name := recv
		if ast.IsPropertyAccessExpression(recv) {
			name = recv.Name()
		} else if !ast.IsIdentifier(recv) {
			return false
		}
		sym := c.GetSymbolAtLocation(name)
		if sym == nil {
			return true
		}
		if sym.Flags&ast.SymbolFlagsAlias != 0 {
			if c.GetTypeOnlyAliasDeclaration(sym) != nil {
				return true
			}
			sym = c.GetAliasedSymbol(sym)
		}
		for _, root := range c.GetRootSymbols(sym) {
			if len(root.Declarations) > 1 && root.Flags&(ast.SymbolFlagsProperty|ast.SymbolFlagsVariable) != 0 {
				return true
			}
			for _, d := range root.Declarations {
				file := ast.GetSourceFileOfNode(d)
				if file == nil || bindingError(file, d) {
					return true
				}
			}
		}
		if name == recv {
			return false
		}
		recv = recv.AsPropertyAccessExpression().Expression
	}
}

func bindingError(file *ast.SourceFile, d *ast.Node) bool {
	for _, diag := range file.BindDiagnostics() {
		if diag.Pos() < d.End() && diag.End() > d.Pos() {
			return true
		}
	}
	return false
}
