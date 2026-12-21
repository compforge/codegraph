package ecmascript

import (
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/internal/language/module"
)

func Environment() module.Environment {
	return module.Environment{Manifest: "package.json", Builtin: builtin, Library: library}
}

// +spec=Type aliases such as Record are absent from the runtime namespace.
// +link=component://docs/compiler.md#语义环境
func builtin(name string, space ir.BindingSpace) bool {
	// The ES2023 inventory omits compiler globals, the host WebAssembly
	// namespace and the newer Iterator constructor recognized by the adapter.
	switch name {
	case "globalThis", "undefined", "WebAssembly", "Iterator":
		return true
	}
	return standardGlobal(name)&space != 0
}

// +spec=Generated results only fill missing returns, preserving generic substitutions and callback context.
// +link=component://docs/languages.md#标准库类型模型
func standardMethods(model *ir.LibraryType, result ir.Type, names ...string) {
	if model.Methods == nil {
		model.Methods = make(map[string]ir.LibraryMethod, len(names))
	}
	for _, name := range names {
		method := model.Methods[name]
		if result.Known() && len(method.Results) == 0 {
			method.Results = []ir.Type{result}
		}
		model.Methods[name] = method
	}
}
