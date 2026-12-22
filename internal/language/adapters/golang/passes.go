package golang

import "github.com/compforge/codegraph/internal/pass"

func Passes() pass.Plan {
	return pass.Plan{
		Link: []pass.Step{
			{Name: "imports", Run: bindImports},
			{Name: "receivers", Run: bindReceivers},
			{Name: "heritage", Run: bindHeritage},
		},
		Bind: []pass.Step{
			{Name: "contracts", Run: contracts},
			{Name: "names", Run: names},
			{Name: "signatures", Run: signatures},
			{Name: "callables", Run: callables},
			{Name: "inference", Run: expressions},
			{Name: "members", Run: members},
			{Name: "references", Run: references},
		},
		Calls: []pass.Step{
			{Name: "calls", Run: calls},
			{Name: "arguments", Run: arguments},
			{Name: "dispatch", Run: dispatch},
		},
		Refine: []pass.Step{{Name: "type roles", Run: typeRoles}},
	}
}
