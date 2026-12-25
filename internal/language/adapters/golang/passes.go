package golang

import (
	"github.com/compforge/codegraph/internal/analysis/flow"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/internal/pass"
)

// +spec=Create one checker per Go unit. Shared adapter registrations and
// detached extraction facts must never retain a FileSet or package view.
// +link=component://docs/pass.md#编译顺序
func Passes() pass.Plan {
	c := newChecker()
	return pass.Plan{
		// +spec=Go type declarations cannot provide runtime values, even
		// when an incomplete package leaves a name without an SDK object.
		// +link=component://docs/pass.md#依赖发现的输入
		DiscoveryRules: ir.DiscoveryRules{TypeOnlyDeclarations: true, QualifyCallDiagnostics: true},
		Link: []pass.Step{
			{Name: "imports", Run: bindImports},
			{Name: "receivers", Run: c.bindReceivers},
			{Name: "heritage", Run: c.bindHeritage},
		},
		Bind: []pass.Step{
			{Name: "contracts", Run: c.contracts},
			{Name: "names", Run: c.names},
			{Name: "signatures", Run: c.signatures},
			{Name: "callables", Run: callables},
			{Name: "inference", Run: c.expressions},
			{Name: "members", Run: c.members},
			{Name: "references", Run: c.references},
		},
		Calls: []pass.Step{
			{Name: "calls", Run: c.calls},
			{Name: "arguments", Run: c.arguments},
			{Name: "interface dispatch", Run: flow.DispatchInterfaces},
			{Name: "callback dispatch", Run: c.dispatchCallbacks},
		},
	}
}
