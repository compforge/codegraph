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

	"github.com/compforge/codegraph/internal/language/adapters/ecmascript/tsprogram"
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
	return tsprogram.New(files, roots, paths), nil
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
			if ast.IsMethodDeclaration(n) && ast.IsClassDeclaration(n.Parent) {
				checkContracts(ctx, c, sf, path, n, wanted, out)
			}
			if recv, name := tsprogram.MemberOperand(n); recv != nil {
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
	if ast.IsBindingElement(name.Parent) || ast.IsElementAccessExpression(name.Parent) {
		sym = c.GetPropertyOfType(t, name.Text())
	}
	if sym == nil || sym.Flags&ast.SymbolFlagsOptional != 0 {
		return pkg.ReceiverType{}, false
	}
	roots := c.GetRootSymbols(sym)
	if len(roots) == 1 && len(roots[0].Declarations) == 2 {
		a, b := roots[0].Declarations[0], roots[0].Declarations[1]
		if ast.IsAccessor(a) && ast.IsAccessor(b) && a.Kind != b.Kind && a.Parent == b.Parent && stableReceiver(c, t, recv) {
			if ast.IsSetAccessorDeclaration(a) != ast.IsAssignmentTarget(name.Parent) {
				a = b
			}
			if member := sourceName(a); member.Path != "" {
				return pkg.ReceiverType{Member: member}, true
			}
		}
	}
	if proof, ok := sourceMember(c, t, recv, roots); ok {
		return proof, true
	}
	var origin pkg.TargetOrigin
	method := true
	for _, root := range roots {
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

func sourceName(decl *ast.Node) pkg.Location {
	file := ast.GetSourceFileOfNode(decl)
	if file == nil || !strings.HasPrefix(file.FileName(), "/src/") || len(file.BindDiagnostics()) != 0 {
		return pkg.Location{}
	}
	return pkg.Location{Path: strings.TrimPrefix(file.FileName(), "/src/"),
		StartByte: scanner.GetTokenPosOfNode(decl.Name(), file, false), EndByte: decl.Name().End()}
}

// An open key set cannot prove that the property survived a mapped
// type. For contextually typed parameters, require agreement across overloads.
func stableReceiver(c *checker.Checker, t *checker.Type, recv *ast.Node) bool {
	for _, arg := range t.Alias().TypeArguments() {
		if openOperand(arg) {
			return false
		}
	}
	if ast.IsCallExpression(recv) && slices.ContainsFunc(recv.Arguments(), ast.IsSpreadElement) {
		return false
	}
	if !ast.IsIdentifier(recv) {
		return true
	}
	sym := c.GetSymbolAtLocation(recv)
	if sym == nil || len(sym.Declarations) != 1 {
		return true
	}
	decl := sym.Declarations[0]
	if !ast.IsParameterDeclaration(decl) || decl.Type() != nil {
		return true
	}
	fn := decl.Parent
	if ast.IsMethodDeclaration(fn) && ast.IsComputedPropertyName(fn.Name()) {
		return false
	}
	call := fn.Parent
	if !ast.IsCallExpression(call) {
		return true
	}
	if slices.ContainsFunc(call.Arguments(), ast.IsSpreadElement) {
		return false
	}
	signatures := c.GetCallSignatures(c.GetTypeAtLocation(call.Expression()))
	if len(signatures) <= 1 {
		return len(signatures) == 1
	}
	// +why=Overloads can differ in their result while agreeing on the
	// callback input. Require the same SDK type at this parameter on every path.
	arg, param := slices.Index(call.Arguments(), fn), slices.Index(fn.Parameters(), decl)
	if arg < 0 || param < 0 {
		return false
	}
	for _, sig := range signatures {
		callback := c.GetCallSignatures(c.GetTypeAtPosition(sig, arg))
		if len(callback) != 1 || c.GetTypeAtPosition(callback[0], param) != t {
			return false
		}
	}
	return true
}

func openOperand(t *checker.Type) bool {
	if t.IsUnion() || t.IsIntersection() {
		return slices.ContainsFunc(t.Types(), openOperand)
	}
	return t.Flags()&checker.TypeFlagsInstantiable != 0
}

// +spec=Map the selected symbol back to its source, including instantiated
// signatures. A union with distinct declarations has no single target.
// +link=component://docs/compiler.md#编译器提供的接收者类型
func sourceMember(c *checker.Checker, t *checker.Type, recv *ast.Node, roots []*ast.Symbol) (pkg.ReceiverType, bool) {
	if len(roots) != 1 || len(roots[0].Declarations) != 1 || roots[0].Flags&ast.SymbolFlagsOptional != 0 {
		return pkg.ReceiverType{}, false
	}
	d := roots[0].Declarations[0]
	if ast.IsMethodSignatureDeclaration(d) && !ast.IsInterfaceDeclaration(d.Parent) {
		return pkg.ReceiverType{}, false
	}
	if !stableReceiver(c, t, recv) {
		return pkg.ReceiverType{}, false
	}
	switch d.Kind {
	case ast.KindMethodDeclaration, ast.KindMethodSignature, ast.KindPropertyDeclaration, ast.KindPropertySignature,
		ast.KindPropertyAssignment, ast.KindShorthandPropertyAssignment, ast.KindGetAccessor, ast.KindSetAccessor, ast.KindEnumMember:
	default:
		return pkg.ReceiverType{}, false
	}
	if d.Name() == nil || !ast.IsIdentifier(d.Name()) && !ast.IsStringLiteralLike(d.Name()) {
		return pkg.ReceiverType{}, false
	}
	proof := pkg.ReceiverType{Member: sourceName(d)}
	if proof.Member.Path == "" {
		return pkg.ReceiverType{}, false
	}
	if class := c.GetApparentType(t).Symbol(); class != nil && len(class.Declarations) == 1 {
		decl := class.Declarations[0]
		if ast.IsClassDeclaration(decl) && decl.Name() != nil {
			proof.Class = sourceName(decl)
		}
	}
	// A recovered signature can point to the first of several imports.
	// Require a concrete function identity for the shared binder to confirm.
	if ast.IsCallExpression(recv) && ast.IsIdentifier(recv.Expression()) {
		if conflictingReceiver(c, recv.Expression()) {
			return pkg.ReceiverType{}, false
		}
		sig := c.GetResolvedSignature(recv)
		if sig == nil {
			return pkg.ReceiverType{}, false
		}
		fn := sig.Declaration()
		if fn == nil || !ast.IsFunctionDeclaration(fn) || fn.Name() == nil || !consistentArguments(c, recv, sig) {
			return pkg.ReceiverType{}, false
		}
		proof.Function = sourceName(fn)
		if proof.Function.Path == "" {
			return pkg.ReceiverType{}, false
		}
		proof.CalleeEndByte = recv.Expression().End()
	}
	return proof, true
}

// +why=Structural compatibility can collapse distinct class symbols to
// one inferred T. That is insufficient evidence for a declaration edge.
// The SDK still owns substitution and assignability.
func consistentArguments(c *checker.Checker, call *ast.Node, resolved *checker.Signature) bool {
	args := call.Arguments()
	if len(args) < resolved.MinArgumentCount() {
		return false
	}
	declared := c.GetSignatureFromDeclaration(resolved.Declaration())
	if len(declared.TypeParameters()) == 0 {
		return true
	}
	seen := map[*checker.Type]*ast.Symbol{}
	for i, arg := range args {
		if i >= len(resolved.Parameters()) {
			break
		}
		got := c.GetTypeAtLocation(arg)
		if !c.IsTypeAssignableTo(got, c.GetTypeAtPosition(resolved, i)) {
			return false
		}
		if len(call.TypeArguments()) != 0 || !got.IsClass() {
			continue
		}
		param := c.GetTypeAtPosition(declared, i)
		if param.IsTypeParameter() {
			if prev := seen[param]; prev != nil && prev != got.Symbol() {
				return false
			}
			seen[param] = got.Symbol()
		}
	}
	return true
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
