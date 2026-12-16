package golang

import "github.com/compforge/codegraph/internal/compiler/pass"

func Passes() pass.Set {
	return pass.Set{
		pass.Imports:    bindImports,
		pass.Receivers:  bindReceivers,
		pass.Heritage:   bindHeritage,
		pass.Contracts:  contracts,
		pass.Values:     values,
		pass.References: references,
		pass.Calls:      calls,
		pass.Arguments:  arguments,
		pass.Dispatch:   dispatch,
	}
}
