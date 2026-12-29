package golang

import (
	"github.com/compforge/codegraph/internal/extension"
	"github.com/compforge/codegraph/internal/ir"
)

// +spec=Create one checker per Go unit. Shared adapter registrations and
// detached extraction facts must never retain a FileSet or package view.
// +link=component://docs/compiler/pipeline.md#编译顺序
func Pipeline() extension.Pipeline {
	c := &checker{}
	return extension.Pipeline{
		State: c,
		// +spec=Go type declarations cannot provide runtime values, even
		// when an incomplete package leaves a name without an SDK object.
		// +link=component://docs/compiler/pipeline.md#依赖发现的输入
		DiscoveryRules: ir.DiscoveryRules{TypeOnlyDeclarations: true, QualifyCallDiagnostics: true},
		Link: []extension.Pass{
			{Name: "imports", Run: bindImports},
			{Name: "receivers", Run: c.bindReceivers},
			{Name: "heritage", Run: c.bindHeritage},
		},
		Bind: []extension.Pass{
			{Name: "contracts", Run: c.contracts},
			{Name: "names", Run: c.names},
			{Name: "signatures", Run: c.signatures},
			{Name: "callables", Run: callables},
			{Name: "inference", Run: c.expressions},
			{Name: "members", Run: c.members},
			{Name: "references", Run: c.references},
		},
		PrepareCalls: []extension.Pass{{Name: "prepare Go calls", Run: c.prepareCalls}},
		Calls:        []ir.CallOperation{ir.ResolveChecked, ir.BindInterfaceArguments, ir.DispatchInterfaces, ir.DispatchCallbacks},
	}
}
