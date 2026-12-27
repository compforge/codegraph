package ecmascript

import (
	"context"
	"strings"
	"sync"

	"github.com/buke/typescript-go-internal/v7/pkg/ast"
	"github.com/buke/typescript-go-internal/v7/pkg/core"
	"github.com/buke/typescript-go-internal/v7/pkg/scanner"
	"github.com/buke/typescript-go-internal/v7/pkg/tspath"

	"github.com/compforge/codegraph/internal/compiler/ir"
	"github.com/compforge/codegraph/internal/frontend/ecmascript/tsprogram"
)

type libraryApplication struct {
	kind  ir.IntrinsicType
	arity int
}

type standardEnvironment struct {
	globals      map[string]ir.BindingSpace
	applications map[string]libraryApplication
	// Receiver-only providers use the four public builtin spellings. A
	// present key distinguishes a property (false) from a method (true).
	members map[string]map[string]bool
}

var standard = sync.OnceValue(loadStandard)

func builtin(name string, space ir.BindingSpace) bool {
	switch name {
	case "globalThis", "undefined", "WebAssembly", "Iterator":
		return true
	}
	return standard().globals[name]&space != 0
}

// +spec=Only detached library facts are shared. No workspace declaration
// participates in the standard program or survives in the process cache.
// +link=component://docs/frontend/typescript.md#标准库类型模型
func loadStandard() standardEnvironment {
	const source = "/src/standard.ts"
	ctx := context.Background()
	host := tsprogram.Host(map[string]string{source: ""})
	program, err := tsprogram.New(ctx, host, []tspath.RootedFilePath{source}, nil)
	if err != nil {
		panic(err)
	}
	c, release := program.GetTypeChecker(ctx)
	defer release()
	file := program.GetSourceFile(source).AsNode()
	env := standardEnvironment{
		globals:      map[string]ir.BindingSpace{},
		applications: map[string]libraryApplication{},
		members:      map[string]map[string]bool{},
	}
	receivers := map[string]string{"String": "string", "Number": "number", "Boolean": "boolean", "Array": "?[]"}
	for _, s := range c.GetSymbolsInScope(file, ast.SymbolFlagsType|ast.SymbolFlagsValue) {
		if len(s.Declarations()) == 0 {
			continue
		}
		if s.Flags()&ast.SymbolFlagsType != 0 {
			env.globals[s.Name()] |= ir.TypeSpace
		}
		if s.Flags()&ast.SymbolFlagsValue != 0 {
			env.globals[s.Name()] |= ir.ValueSpace
		}
		switch s.Name() {
		case "Map", "Set", "ReadonlyMap", "ReadonlySet":
			name := strings.TrimPrefix(s.Name(), "Readonly")
			env.applications[s.Name()] = libraryApplication{
				kind:  ir.IntrinsicType("ecmascript." + name),
				arity: len(c.GetLocalTypeParametersOfClassOrInterfaceOrTypeAlias(s)),
			}
		}
		key, ok := receivers[s.Name()]
		if !ok {
			continue
		}
		members := map[string]bool{}
		for _, member := range c.GetPropertiesOfType(c.GetDeclaredTypeOfSymbol(s)) {
			if member.Flags()&ast.SymbolFlagsOptional == 0 && scanner.IsIdentifierText(member.Name(), core.LanguageVariantStandard) {
				members[member.Name()] = member.Flags()&ast.SymbolFlagsMethod != 0
			}
		}
		env.members[key] = members
	}
	return env
}
