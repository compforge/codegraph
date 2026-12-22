package ecmascript

import (
	"context"
	"slices"
	"sync"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/checker"
	"github.com/buke/typescript-go-internal/v7/pkg/core"
	"github.com/buke/typescript-go-internal/v7/pkg/scanner"

	"github.com/compforge/codegraph/internal/analysis/types"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/internal/language/adapters/ecmascript/tsprogram"
	"github.com/compforge/codegraph/internal/language/module"
)

type standardEnvironment struct {
	library   ir.Library
	globals   map[string]ir.BindingSpace
	instances map[string]ir.IntrinsicType
}

var standard = sync.OnceValue(loadStandard)

func Environment() module.Environment {
	return module.Environment{Manifest: "package.json", Builtin: builtin, Library: standard().library}
}

func standardInstance(name string) ir.IntrinsicType { return standard().instances[name] }

func builtin(name string, space ir.BindingSpace) bool {
	switch name {
	case "globalThis", "undefined", "WebAssembly", "Iterator":
		return true
	}
	return standard().globals[name]&space != 0
}

// +spec=Only detached library facts are shared. No workspace declaration
// participates in the standard program or survives in the process cache.
// +link=component://docs/languages.md#标准库类型模型
func loadStandard() standardEnvironment {
	const source = "/src/standard.ts"
	const mapType ir.IntrinsicType = "ecmascript.Map"
	const setType ir.IntrinsicType = "ecmascript.Set"
	program := tsprogram.New(map[string]string{source: ""}, []string{source}, nil)
	c, release := program.GetTypeChecker(context.Background())
	defer release()
	file := program.GetSourceFile(source).AsNode()
	env := standardEnvironment{
		library: ir.Library{
			Applications: map[string]ir.IntrinsicType{"Map": mapType, "ReadonlyMap": mapType, "Set": setType, "ReadonlySet": setType},
			Types:        map[ir.IntrinsicType]ir.LibraryType{},
			Layers:       map[ir.TypeLayer]ir.LibraryType{},
		},
		globals:   map[string]ir.BindingSpace{},
		instances: map[string]ir.IntrinsicType{},
	}
	receivers := map[string]ir.IntrinsicType{"String": ir.String, "Number": ir.Number, "Boolean": ir.Boolean, "Map": mapType, "Set": setType}
	layers := map[string]ir.TypeLayer{"Array": ir.ArrayLayer, "Promise": ir.PromiseLayer}
	symbols := map[string]*ast.Symbol{}
	projection := libraryProjection{checker: c, file: file, instances: map[*ast.Symbol]ir.IntrinsicType{}}
	for _, s := range c.GetSymbolsInScope(file, ast.SymbolFlagsType|ast.SymbolFlagsValue) {
		if len(s.Declarations) == 0 {
			continue
		}
		if s.Flags&ast.SymbolFlagsType != 0 {
			env.globals[s.Name] |= ir.TypeSpace
		}
		if s.Flags&ast.SymbolFlagsValue != 0 {
			env.globals[s.Name] |= ir.ValueSpace
		}
		symbols[s.Name] = s
		if _, ok := layers[s.Name]; ok || receivers[s.Name] != "" || s.Name == "Function" || s.Name == "Object" {
			continue
		}
		if s.Flags&ast.SymbolFlagsInterface != 0 && s.Flags&ast.SymbolFlagsValue != 0 && standardConstructor(c, s, file) {
			kind := ir.IntrinsicType("ecmascript." + s.Name)
			env.instances[s.Name] = kind
			projection.instances[s] = kind
			receivers[s.Name] = kind
		}
	}
	for name, kind := range receivers {
		model := projection.members(symbols[name])
		if env.library.Applications[name] != "" {
			model.Arity = len(c.GetLocalTypeParametersOfClassOrInterfaceOrTypeAlias(symbols[name]))
		}
		env.library.Types[kind] = model
	}
	for name, layer := range layers {
		env.library.Layers[layer] = projection.members(symbols[name])
	}
	return env
}

// Instances erase only parameters that the SDK can default. Error subclasses
// inherit extra constructor signatures from their direct base.
func standardConstructor(c *checker.Checker, s *ast.Symbol, file *ast.Node) bool {
	for _, param := range c.GetLocalTypeParametersOfClassOrInterfaceOrTypeAlias(s) {
		if c.GetDefaultFromTypeParameter(param) == nil {
			return false
		}
	}
	t := c.GetDeclaredTypeOfSymbol(s)
	ctor := c.GetTypeOfSymbolAtLocation(s, file)
	own := false
	for _, sig := range c.GetConstructSignatures(ctor) {
		ret := c.GetReturnTypeOfSignature(sig)
		if ret.Symbol() == s {
			own = true
			continue
		}
		if !slices.Contains(c.GetBaseTypes(t), ret) || !slices.ContainsFunc(c.GetBaseTypes(ctor), func(base *checker.Type) bool {
			return slices.Contains(c.GetConstructSignatures(base), sig)
		}) {
			return false
		}
		for _, m := range c.GetPropertiesOfType(t) {
			if c.GetPropertyOfType(ret, m.Name) != m {
				return false
			}
		}
	}
	return own
}

// Symbol identities only live during projection. The cache stores detached IR.
type libraryProjection struct {
	checker   *checker.Checker
	file      *ast.Node
	instances map[*ast.Symbol]ir.IntrinsicType
}

func (p libraryProjection) members(s *ast.Symbol) ir.LibraryType {
	var model ir.LibraryType
	c := p.checker
	for _, sym := range c.GetPropertiesOfType(c.GetDeclaredTypeOfSymbol(s)) {
		if sym.Flags&ast.SymbolFlagsOptional != 0 || !scanner.IsIdentifierText(sym.Name, core.LanguageVariantStandard) {
			continue
		}
		t := c.GetTypeOfSymbolAtLocation(sym, p.file)
		if sym.Flags&ast.SymbolFlagsMethod == 0 {
			if typ := p.result(t); typ.Known() {
				if model.Properties == nil {
					model.Properties = map[string]*ir.Type{}
				}
				model.Properties[sym.Name] = &typ
			}
			continue
		}
		if model.Methods == nil {
			model.Methods = map[string]ir.Signature{}
		}
		var method ir.Signature
		var result ir.Type
		for i, sig := range c.GetCallSignatures(t) {
			r := p.result(c.GetReturnTypeOfSignature(sig))
			if !r.Known() || i > 0 && !r.SameType(result) {
				result = ir.Type{}
				break
			}
			result = r
		}
		if result.Known() {
			method.Results = []ir.Type{result}
		}
		model.Methods[sym.Name] = method
	}
	return model
}

func (p libraryProjection) result(t *checker.Type) ir.Type {
	c := p.checker
	if t.IsTypeParameter() {
		t = c.GetDefaultFromTypeParameter(t)
		if t == nil {
			return ir.Type{}
		}
	}
	r := ir.Type{Confidence: ir.Constrained}
	switch {
	case t.Flags()&checker.TypeFlagsString != 0:
		r.Intrinsic = ir.String
	case t.Flags()&checker.TypeFlagsNumber != 0:
		r.Intrinsic = ir.Number
	case t.Flags()&checker.TypeFlagsBoolean != 0:
		r.Intrinsic = ir.Boolean
	case c.IsArrayType(t) && c.GetTypeArguments(t)[0].Flags()&checker.TypeFlagsString != 0:
		r.Intrinsic = ir.String
		return types.ArrayOf(r)
	case t.IsUnion():
		var parts []ir.Type
		for _, part := range t.Types() {
			if p.instances[part.Symbol()] == "" {
				return ir.Type{}
			}
			parts = append(parts, ir.Type{Intrinsic: p.instances[part.Symbol()], Confidence: ir.Constrained})
		}
		return types.Join(parts)
	default:
		r.Intrinsic = p.instances[t.Symbol()]
	}
	return r
}
